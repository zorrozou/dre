package f2fs

import (
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

type file struct {
	id    uint32
	paths []f.Link
}
type scanner struct {
	cp     *checkpoint
	files  []*file
	issues []f.Finding
}

func number(n uint32) string { return strconv.FormatUint(uint64(n), 10) }
func (s *scanner) note(reason string) {
	if len(s.issues) < 64 {
		s.issues = append(s.issues, f.Finding{Check: "f2fs checkpoint", Result: "unavailable", Reason: reason})
	}
}
func (d *disk) scan(ctx context.Context) (*scanner, error) {
	s := &scanner{}
	c, n, e := d.choose(ctx)
	if e != nil {
		if !damage(e) {
			return nil, e
		}
		s.note("no consistent supported checkpoint and segment table")
		return s, nil
	}
	s.cp = c
	if n < 2 {
		s.note(fmt.Sprintf("one verified checkpoint pack at block %d, alternative unavailable or inconsistent", c.at))
	}
	type dir struct {
		id, parent uint32
		depth      int
		path       names.Path
	}
	queue := []dir{{id: 3, parent: 3}}
	dirs := map[uint32]bool{3: true}
	byID := map[uint32]*file{}
	var links int
	var total int64
	for i := 0; i < len(queue); i++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		p := queue[i]
		if p.depth > 256 {
			return nil, f.ErrBudget
		}
		x, e := c.inode(ctx, p.id)
		var entries []child
		if e == nil {
			if x.size > 64<<20 {
				return nil, f.ErrBudget
			}
			total += x.size
			if total > 128<<20 {
				return nil, f.ErrBudget
			}
			entries, e = c.directory(ctx, x, p.parent)
		}
		if e != nil {
			if !damage(e) {
				return nil, e
			}
			s.note("directory " + number(p.id) + " invalid or incomplete")
			continue
		}
		links += len(entries)
		if links > maxNodes {
			return nil, f.ErrBudget
		}
		for _, child := range entries {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			if child.kind > 2 {
				continue
			}
			path, ok := p.path.Child(child.name)
			if !ok {
				s.note("path exceeds limit")
				continue
			}
			total += int64(len(path.String()) + len(path.Original().Hex))
			if total > 128<<20 {
				return nil, f.ErrBudget
			}
			if dirs[child.id] || child.kind == 2 && byID[child.id] != nil {
				s.note("conflicting identities or repeated directory")
				s.files = nil
				return s, nil
			}
			if child.kind == 2 {
				dirs[child.id] = true
				queue = append(queue, dir{child.id, p.id, p.depth + 1, path})
				continue
			}
			item := byID[child.id]
			if item == nil {
				item = &file{id: child.id}
				byID[child.id] = item
				s.files = append(s.files, item)
			}
			if len(item.paths) >= 1024 {
				return nil, f.ErrBudget
			}
			item.paths = append(item.paths, f.Named(f.Link{Parent: number(p.id), Visibility: f.Visible, Proven: true, Reason: "F2FS occupied directory slots and matching inode at checkpoint"}, path))
		}
	}
	return s, nil
}

func (c *checkpoint) object(ctx context.Context, item *file) (f.Object, error) {
	x, e := c.inode(ctx, item.id)
	if e != nil {
		return f.Object{}, e
	}
	if x.kind != 8 || uint32(len(item.paths)) > x.links {
		return f.Object{}, f.ErrCorrupt
	}
	r, e := c.runs(ctx, x)
	if e != nil {
		return f.Object{}, e
	}
	ev := []f.Finding{
		{Check: "checkpoint", Result: "selected", Reason: fmt.Sprintf("version %d, pack %d, valid blocks %d, NAT overrides %d, SIT overrides %d", c.version, c.at, u64(c.header, 16), len(c.nodes), c.sitOverrides)},
		{Check: "inode", Result: "mapped", Reason: fmt.Sprintf("node %d at block %d, NAT version %d, node and segment ownership checked", x.id, x.address, x.version)},
	}
	if c.features&inodeCRC != 0 {
		ev = append(ev, f.Finding{Check: "inode checksum", Result: "passed", Reason: "F2FS UUID, inode number, generation and node checksum agree"})
	}
	return f.Object{Key: f.Key{Volume: c.id, Object: number(x.id), Generation: number(x.gen), Snapshot: fmt.Sprintf("cp-%016x", c.version)}, Size: x.size, Status: f.Live, Links: item.paths, Runs: r, Evidence: ev}, nil
}
func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	var b f.Batch
	if cursor > uint64(len(s.files)) || limit < 1 {
		return b, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return b, e
	}
	if cursor == 0 {
		b.Issues = append(b.Issues, s.issues...)
	}
	next := int(cursor)
	runs := 0
	for next < len(s.files) && next-int(cursor) < min(limit, 64) && runs < 4096 {
		item := s.files[next]
		next++
		o, e := s.cp.object(ctx, item)
		if e != nil {
			if !damage(e) {
				return f.Batch{}, e
			}
			b.Issues = append(b.Issues, f.Finding{Check: "f2fs file", Result: "unavailable", Reason: "invalid node, size or ownership for inode " + number(item.id)})
			continue
		}
		b.Objects = append(b.Objects, o)
		runs += len(o.Runs)
	}
	b.Next = uint64(next)
	b.Done = next == len(s.files)
	return b, nil
}
