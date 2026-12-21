package erofs

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	u "github.com/zorrozou/dre/pkg/usage"
)

type dirent struct {
	nid  uint64
	kind int
	name string
	at   int64
}

// Each directory block has a fixed-width index and a trailing string
// table. Validate the entire block before any name enters an authorization.
func unpack(b []byte, at int64) ([]dirent, error) {
	if len(b) < 12 {
		return nil, f.ErrCorrupt
	}
	start := int(u16(b[8:]))
	if start < 12 || start%12 != 0 || start >= len(b) {
		return nil, f.ErrCorrupt
	}
	entries := make([]dirent, 0, start/12)
	for i := 0; i < start; i += 12 {
		x := b[i : i+12]
		pos := int(u16(x[8:]))
		end := len(b)
		if i+12 < start {
			end = int(u16(b[i+20:]))
		}
		if pos < start || end <= pos || end > len(b) || x[10] > 7 || x[11] != 0 {
			return nil, f.ErrCorrupt
		}
		item := b[pos:end]
		if j := bytes.IndexByte(item, 0); j >= 0 {
			if i+12 < start || !allZero(item[j:]) {
				return nil, f.ErrCorrupt
			}
			item = item[:j]
		}
		name := string(item)
		if len(name) == 0 || len(name) > 255 || strings.Contains(name, "/") || len(entries) > 0 && name <= entries[len(entries)-1].name {
			return nil, f.ErrCorrupt
		}
		entries = append(entries, dirent{nid: u64(x), kind: int(x[10]), name: name, at: at + int64(i)})
	}
	return entries, nil
}
func (d *disk) dir(ctx context.Context, n *inode, parent uint64, budget int) ([]dirent, error) {
	if n.size == 0 || n.size > 16<<20 || n.kind != folder || n.unsupported {
		return nil, f.ErrCorrupt
	}
	var list []dirent
	var prev string
	dot, back := false, false
	for _, r := range n.runs {
		if r.State != f.Data || r.Member != d.m.ID {
			return nil, f.ErrCorrupt
		}
		for skip := int64(0); skip < r.Length; skip += d.unit {
			at := r.Physical + skip
			b, e := d.exact(ctx, at, min(d.unit, r.Length-skip))
			if e != nil {
				return nil, e
			}
			entries, e := unpack(b, at)
			if e != nil {
				return nil, e
			}
			if len(entries) > budget {
				return nil, f.ErrBudget
			}
			budget -= len(entries)
			for _, x := range entries {
				if x.name <= prev {
					return nil, f.ErrCorrupt
				}
				prev = x.name
				switch x.name {
				case ".":
					if x.nid != n.nid || x.kind != folder {
						return nil, f.ErrCorrupt
					}
					dot = true
				case "..":
					if x.nid != parent || x.kind != folder {
						return nil, f.ErrCorrupt
					}
					back = true
				default:
					list = append(list, x)
				}
			}
		}
	}
	if !dot || !back {
		return nil, f.ErrCorrupt
	}
	return list, nil
}

func (d *disk) scan(ctx context.Context, s *scanner) error {
	root, e := d.node(ctx, d.root)
	if e != nil {
		return e
	}
	if root.kind != folder {
		return f.ErrCorrupt
	}
	type task struct {
		n      *inode
		parent uint64
		path   names.Path
		depth  int
	}
	queue := []task{{n: root, parent: d.root}}
	byID := map[uint64]*inode{root.nid: root}
	order := []*inode{root}
	remaining, cost := maxEntries, 16<<20
	claims := len(root.claims) + 1
	for len(queue) > 0 {
		if e := ctx.Err(); e != nil {
			return e
		}
		q := queue[0]
		queue = queue[1:]
		if q.depth > 256 {
			return f.ErrBudget
		}
		records, e := d.dir(ctx, q.n, q.parent, remaining)
		if e == f.ErrGap || e == f.ErrCorrupt {
			if q.depth == 0 {
				return e
			}
			s.note("unavailable or inconsistent directory nid " + id(q.n.nid))
			continue
		}
		if e != nil {
			return e
		}
		remaining -= len(records) + 2
		for _, x := range records {
			if e := ctx.Err(); e != nil {
				return e
			}
			path, ok := q.path.Child(x.name)
			if !ok {
				return f.ErrCorrupt
			}
			cost -= path.Cost()
			if cost < 0 {
				return f.ErrBudget
			}
			n, seen := byID[x.nid]
			if !seen {
				if uint64(len(byID)) >= d.inos {
					return f.ErrCorrupt
				}
				n, e = d.node(ctx, x.nid)
				if e == f.ErrGap || e == f.ErrCorrupt {
					byID[x.nid] = nil
					s.note(fmt.Sprintf("invalid inode %d from entry byte %d", x.nid, x.at))
					continue
				}
				if e != nil {
					return e
				}
				claims += len(n.claims) + 1
				if claims > maxClaims {
					return f.ErrBudget
				}
				order = append(order, n)
				byID[x.nid] = n
			}
			if n == nil {
				continue
			}
			if x.kind != 0 && x.kind != n.kind {
				return f.ErrCorrupt
			}
			switch n.kind {
			case folder:
				if seen {
					return f.ErrCorrupt
				}
				queue = append(queue, task{n, q.n.nid, path, q.depth + 1})
			case regular:
				if len(n.refs) >= 1024 {
					return f.ErrBudget
				}
				l := f.Link{Parent: id(q.n.nid), Visibility: f.Visible, Proven: true, Reason: fmt.Sprintf("EROFS sorted entry byte %d and directory ancestry", x.at)}
				n.refs = append(n.refs, f.Named(l, path))
			}
		}
	}
	var refs []u.Claim
	var owners []*inode
	for _, n := range order {
		d.structural = append(d.structural, u.Claim{Member: d.m.ID, Span: f.Span{Offset: n.at, Length: n.end - n.at}})
		if n.kind != regular {
			d.structural = append(d.structural, n.claims...)
			continue
		}
		for _, r := range n.claims {
			refs = append(refs, r)
			owners = append(owners, n)
		}
	}
	hits, e := u.FindOverlaps(ctx, d.slots, d.structural)
	if e != nil {
		return e
	}
	if len(hits) > 0 {
		return f.ErrCorrupt
	}
	hits, e = u.FindOverlaps(ctx, d.slots, append(refs, d.structural...))
	if e != nil {
		return e
	}
	bad := map[*inode]bool{}
	for _, hit := range hits {
		if hit.Index < len(owners) {
			bad[owners[hit.Index]] = true
		}
	}
	slices.SortFunc(order, func(a, b *inode) int {
		if a.nid < b.nid {
			return -1
		}
		if a.nid > b.nid {
			return 1
		}
		return 0
	})
	for _, n := range order {
		if n.kind != regular {
			continue
		}
		if n.unsupported || bad[n] || len(n.refs) != int(n.links) {
			s.note(fmt.Sprintf("nid %d unresolved layout %d, physical conflict or incomplete link set", n.nid, n.layout))
			continue
		}
		s.files = append(s.files, d.object(n))
	}
	return ctx.Err()
}
