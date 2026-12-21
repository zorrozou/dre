package udf

import (
	"context"
	"fmt"
	"slices"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	u "github.com/zorrozou/dre/pkg/usage"
)

func component(b []byte) (string, error) {
	s, ok := names.Decode(string(b), names.OSTACS0)
	if !ok || s == "." || s == ".." || strings.ContainsAny(s, "/\x00") {
		return "", f.ErrCorrupt
	}
	return s, nil
}

type entry struct {
	at     uint32
	name   string
	dir    bool
	offset int64
}

// Directory records are four-byte aligned and may straddle two extents.
// The tag's location is the partition block containing its first byte.
func (d *disk) children(ctx context.Context, n *inode, parent uint32, budget *int) ([]entry, error) {
	if n.size < 40 || n.size > 16<<20 {
		return nil, f.ErrCorrupt
	}
	data := make([]byte, 0, n.size)
	for _, r := range n.runs {
		if r.State != f.Data || r.Offset != int64(len(data)) {
			return nil, f.ErrCorrupt
		}
		b, e := exact(ctx, d.m, r.Physical, r.Length)
		if e != nil {
			return nil, e
		}
		data = append(data, b...)
	}
	used := make(map[string]bool)
	var list []entry
	segment := 0
	for off := int64(0); off < n.size; {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if *budget <= 0 {
			return nil, f.ErrBudget
		}
		*budget--
		for segment < len(n.runs) && n.runs[segment].End() <= off {
			segment++
		}
		if segment >= len(n.runs) {
			return nil, f.ErrCorrupt
		}
		r := n.runs[segment]
		location := (r.Physical+off-r.Offset)/d.block - d.part.start
		b, e := tag(data[off:], location, d.version)
		if e != nil || len(b) < 40 || h(b, 0) != 257 || h(b, 16) != 1 || b[18]&^byte(15) != 0 {
			return nil, f.ErrCorrupt
		}
		flags := b[18]
		head := 38 + int(h(b, 36))
		end := head + int(b[19])
		if (head-38)%4 != 0 || (end+3)&^3 != len(b) || !zero(b[end:]) {
			return nil, f.ErrCorrupt
		}
		if off == 0 {
			target, e := d.reference(b[20:36])
			if e != nil || target != parent || flags != 10 || b[19] != 0 {
				return nil, f.ErrCorrupt
			}
		} else if flags&8 != 0 {
			return nil, f.ErrCorrupt
		} else if flags&4 == 0 {
			name, e := component(b[head:end])
			if e != nil {
				return nil, e
			}
			if used[name] {
				return nil, f.ErrCorrupt
			}
			used[name] = true
			target, e := d.reference(b[20:36])
			if e != nil {
				return nil, e
			}
			list = append(list, entry{target, string(b[head:end]), flags&2 != 0, off})
		}
		off += int64(len(b))
	}
	return list, nil
}

type scanner struct {
	files  []f.Object
	issues []f.Finding
}

func (s *scanner) note(msg string) {
	if len(s.issues) < 64 {
		s.issues = append(s.issues, f.Finding{Check: "UDF namespace", Result: "unavailable", Reason: msg})
	}
}
func (d *disk) scan(ctx context.Context, s *scanner) error {
	root, e := d.inode(ctx, d.root)
	if e != nil {
		return e
	}
	if root.kind != directory {
		return f.ErrCorrupt
	}
	type task struct {
		n      *inode
		parent uint32
		path   names.Path
	}
	tasks := []task{{n: root, parent: d.root}}
	nodes := map[uint32]*inode{root.at: root}
	refs, paths := 131072, 32<<20
	bytesLeft := int64(64 << 20)
	var files []*inode
	for i := 0; i < len(tasks); i++ {
		cur := tasks[i]
		bytesLeft -= cur.n.size
		if bytesLeft < 0 {
			return f.ErrBudget
		}
		children, e := d.children(ctx, cur.n, cur.parent, &refs)
		if e != nil {
			return e
		}
		for _, x := range children {
			if e = ctx.Err(); e != nil {
				return e
			}
			path, ok := cur.path.Append(x.name, names.OSTACS0)
			if !ok {
				return f.ErrCorrupt
			}
			paths -= path.Cost()
			if paths < 0 {
				return f.ErrBudget
			}
			n, known := nodes[x.at]
			if !known {
				if len(nodes) >= 65536 {
					return f.ErrBudget
				}
				n, e = d.inode(ctx, x.at)
				if isolated(e) && !x.dir {
					s.note(fmt.Sprintf("file entry at partition block %d failed its descriptor or extent checks", x.at))
					n = nil
				} else if e != nil {
					return e
				}
				nodes[x.at] = n
				if n != nil && n.kind == ordinary {
					files = append(files, n)
				}
			}
			if n == nil {
				if x.dir {
					return f.ErrCorrupt
				}
				continue
			}
			if x.dir != (n.kind == directory) {
				return f.ErrCorrupt
			}
			switch n.kind {
			case directory:
				if known {
					return f.ErrCorrupt
				}
				tasks = append(tasks, task{n, cur.n.at, path})
			case ordinary:
				if len(n.refs) >= 1024 {
					return f.ErrBudget
				}
				link := f.Link{Parent: id(cur.n.at), Visibility: f.Visible, Proven: true, Reason: fmt.Sprintf("UDF directory %d, descriptor at byte %d, recorded parent and CS0 name", cur.n.at, x.offset)}
				n.refs = append(n.refs, f.Named(link, path))
			}
		}
	}
	if e := d.available(ctx); e != nil {
		return e
	}
	hits, e := u.FindOverlaps(ctx, []f.Slot{{ID: d.m.ID, Role: d.m.Role, Size: d.m.Size}}, d.claims)
	if e != nil {
		return e
	}
	if len(hits) > 0 {
		return f.ErrCorrupt
	}
	for _, n := range files {
		if len(n.refs) != int(n.links) {
			return f.ErrCorrupt
		}
		s.files = append(s.files, d.object(n))
	}
	return nil
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, now, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || p != now || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	s := &scanner{}
	if strings.HasPrefix(d.proof, "only ") || len(d.anchors) < 2 {
		s.note("redundancy incomplete, " + d.proof)
	}
	e = d.scan(ctx, s)
	if isolated(e) || e == unsupported {
		s.files = nil
		s.note("unsupported or inconsistent file set, allocation descriptors, directory, bitmap, extent ownership or link count")
		return s, nil
	}
	return s, e
}

func (s *scanner) Next(ctx context.Context, cur uint64, limit int) (f.Batch, error) {
	if e := ctx.Err(); e != nil {
		return f.Batch{}, e
	}
	if cur > uint64(len(s.files)) || limit < 1 {
		return f.Batch{}, f.ErrRange
	}
	var b f.Batch
	if cur == 0 {
		b.Issues = slices.Clone(s.issues)
	}
	i, cost := int(cur), 0
	for i < len(s.files) && len(b.Objects) < min(limit, 64) && cost < 4096 {
		o := s.files[i]
		cost += len(o.Links) + len(o.Runs)
		b.Objects = append(b.Objects, o)
		i++
	}
	b.Next = uint64(i)
	b.Done = i == len(s.files)
	return b, nil
}
