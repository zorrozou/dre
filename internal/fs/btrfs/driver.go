package btrfs

import (
	"context"
	"errors"
	"fmt"

	b "github.com/zorrozou/dre/pkg/btree"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.MultiDevice = Driver{}

type scanner struct {
	d     *disk
	files []file
}

func isolated(err error) bool {
	return errors.Is(err, bad) || errors.Is(err, unsupported) || errors.Is(err, b.ErrUnavailable) || errors.Is(err, b.ErrInvalid)
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, q, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || !p.Matched || p.Unsupported != "" || p != q {
		return nil, f.ErrCorrupt
	}
	s := &scanner{d: d}
	if err := d.layout(ctx); err != nil {
		if !isolated(err) {
			return nil, err
		}
		d.note("Btrfs layout", "withheld", err.Error())
		return s, nil
	}
	if e := d.loadSums(ctx); e != nil {
		if !isolated(e) {
			return nil, e
		}
		d.note("checksum-tree", "withheld", e.Error())
	}
	cost := 0
	seen := map[uint64]bool{5: true}
	parents := map[uint64]int{}
	for pair := range d.refs {
		parents[pair[1]]++
	}
	queue := []mount{{id: 5}}
	for len(queue) > 0 {
		m := queue[0]
		queue = queue[1:]
		t, err := d.loadFolder(ctx, m.id)
		if err == nil {
			var more []file
			var subs []mount
			more, subs, err = d.bind(ctx, t, m.prefix, &cost)
			if err == nil {
				s.files = append(s.files, more...)
				for _, child := range subs {
					if parents[child.id] != 1 || seen[child.id] {
						d.note("root-link", "withheld", "duplicate or cyclic tree reference")
						continue
					}
					seen[child.id] = true
					queue = append(queue, child)
				}
			}
		}
		if err != nil {
			if !isolated(err) {
				return nil, err
			}
			d.note("filesystem-tree", "withheld", fmt.Sprintf("tree %d: %v", m.id, err))
		}
	}
	for id := range d.roots {
		if fsTree(id) && !seen[id] {
			d.note("root-link", "withheld", "one or more subvolumes not reachable through verified paths")
			break
		}
	}
	d.sealPages()
	return s, nil
}
func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	if limit < 1 || cursor > uint64(len(s.files)) {
		return f.Batch{}, f.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return f.Batch{}, err
	}
	end := int(cursor) + min(len(s.files)-int(cursor), limit, 128)
	out := f.Batch{Next: uint64(end), Done: end == len(s.files)}
	if cursor == 0 {
		out.Issues = s.d.issues
	}
	for _, x := range s.files[cursor:end] {
		if e := ctx.Err(); e != nil {
			return f.Batch{}, e
		}
		o, err := s.d.object(ctx, x)
		if err != nil {
			return f.Batch{}, err
		}
		out.Objects = append(out.Objects, o)
		if o.Unresolved != "" && len(out.Issues) < 128 {
			out.Issues = append(out.Issues, f.Finding{Check: "file-layout", Result: "withheld", Reason: fmt.Sprintf("tree %d inode %d: %s", x.tree, x.n.id, o.Unresolved)})
		}
	}
	return out, nil
}

func (Driver) Features() f.Features {
	return f.Features{Live: true, RetainedSnapshots: true, Codecs: []string{"lzo1x", "zlib", "zstd"}}
}
