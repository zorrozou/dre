package jffs2

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

type entry struct {
	parent, rev, ino uint32
	name             string
	kind             byte
	at               int64
}

func (d *disk) addEntry(at int64, b []byte) error {
	if checksum(b[:32]) != d.u32(b, 32) || checksum(b[40:]) != d.u32(b, 36) || int(b[28]) != len(b)-40 {
		return f.ErrCorrupt
	}
	row := entry{d.u32(b, 12), d.u32(b, 16), d.u32(b, 20), string(b[40:]), b[29], at}
	if _, ok := (names.Path{}).Child(row.name); !ok || row.parent == 0 || row.ino == 1 {
		return f.ErrCorrupt
	}
	d.entries = append(d.entries, row)
	return nil
}

func (d *disk) build(ctx context.Context, s *scanner) error {
	// Ranks belong to a parent, not to its child or to the whole volume.
	// If a parent has incomparable updates, suppress its outgoing links.
	slices.SortFunc(d.entries, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.parent, b.parent), cmp.Compare(a.name, b.name), cmp.Compare(a.rev, b.rev), cmp.Compare(a.at, b.at))
	})
	byParent := map[uint32][]entry{}
	removed := map[uint32][]entry{}
	current := map[uint32]int{}
	ambiguous := map[uint32]bool{}
	seen := map[[2]uint32]bool{}
	for _, r := range d.entries {
		key := [2]uint32{r.parent, r.rev}
		if seen[key] {
			ambiguous[r.parent] = true
		}
		seen[key] = true
	}
	for i := 0; i < len(d.entries); {
		if e := ctx.Err(); e != nil {
			return e
		}
		j := i + 1
		for j < len(d.entries) && d.entries[j].parent == d.entries[i].parent && d.entries[j].name == d.entries[i].name {
			j++
		}
		top := d.entries[j-1]
		if ambiguous[top.parent] {
			for _, r := range d.entries[i:j] {
				current[r.ino]++
			}
		} else if top.ino != 0 {
			byParent[top.parent] = append(byParent[top.parent], top)
			current[top.ino]++
		} else if j-i > 1 {
			prior := d.entries[j-2]
			if prior.ino != 0 && prior.rev+1 == top.rev && (prior.kind == 0 || prior.kind == 8) {
				removed[top.parent] = append(removed[top.parent], prior)
			}
		}
		i = j
	}

	type dir struct {
		ino   uint32
		path  names.Path
		depth int
	}
	queue := []dir{{ino: 1}}
	live, deleted := map[uint32][]f.Link{}, map[uint32][]f.Link{}
	used := map[uint32]bool{1: true}
	budget := 16 << 20
	for len(queue) > 0 {
		if e := ctx.Err(); e != nil {
			return e
		}
		p := queue[0]
		queue = queue[1:]
		if ambiguous[p.ino] {
			s.note("conflicting entry ranks in directory " + id(p.ino))
			continue
		}
		if node := d.files[p.ino]; node != nil && (node.invalid || node.mode != folder) {
			s.note("unusable parent " + id(p.ino))
			continue
		}
		for _, r := range byParent[p.ino] {
			child, ok := p.path.Child(r.name)
			a := d.files[r.ino]
			if !ok || a == nil || a.invalid {
				s.note(fmt.Sprintf("entry byte %d, missing or conflicting inode or path", r.at))
				continue
			}
			budget -= child.Cost()
			if budget < 0 {
				return f.ErrBudget
			}
			switch a.mode {
			case folder:
				if r.kind != 0 && r.kind != 4 || used[r.ino] || current[r.ino] != 1 || p.depth >= 256 {
					s.note("ambiguous or too deep directory " + id(r.ino))
					continue
				}
				used[r.ino] = true
				queue = append(queue, dir{r.ino, child, p.depth + 1})
			case regular:
				if r.kind != 0 && r.kind != 8 {
					s.note(fmt.Sprintf("entry byte %d, conflicting type", r.at))
					continue
				}
				if len(live[r.ino]) >= 1024 {
					return f.ErrBudget
				}
				l := f.Link{Parent: id(r.parent), Visibility: f.Visible, Proven: true, Reason: fmt.Sprintf("JFFS2 current dirent byte %d parent version %d and checked parent chain", r.at, r.rev)}
				live[r.ino] = append(live[r.ino], f.Named(l, child))
			}
		}
		for _, r := range removed[p.ino] {
			if current[r.ino] != 0 {
				continue
			}
			child, ok := p.path.Child(r.name)
			if !ok {
				continue
			}
			budget -= child.Cost()
			if budget < 0 || len(deleted[r.ino]) >= 1024 {
				return f.ErrBudget
			}
			l := f.Link{Parent: id(r.parent), Visibility: f.Deleted, Reason: fmt.Sprintf("JFFS2 dirent byte %d versions %d and %d, current parent path may differ from former path", r.at, r.rev, r.rev+1)}
			deleted[r.ino] = append(deleted[r.ino], f.Named(l, child))
		}
	}
	var ids []uint32
	for k := range live {
		ids = append(ids, k)
	}
	for k := range deleted {
		ids = append(ids, k)
	}
	slices.Sort(ids)
	for _, ino := range ids {
		if e := ctx.Err(); e != nil {
			return e
		}
		a := d.files[ino]
		if a == nil || a.mode != regular {
			continue
		}
		links, status := live[ino], f.Live
		if len(links) == 0 {
			links, status = deleted[ino], f.Deleted
		}
		obj, e := a.object(ctx, links, status)
		if e == f.ErrCorrupt || e == f.ErrRange {
			s.note("ambiguous file versions " + id(ino))
			continue
		}
		if e != nil {
			return e
		}
		s.files = append(s.files, obj)
	}
	return nil
}
