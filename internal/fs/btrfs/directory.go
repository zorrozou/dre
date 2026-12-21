package btrfs

import (
	"cmp"
	"context"
	"fmt"
	"hash/crc32"
	"slices"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

const (
	regular   = 0100000
	directory = 0040000
	fileType  = 0170000
	maxNames  = 262144
	maxPaths  = 16 << 20
)

type extent struct {
	at int64
	item
}
type inode struct {
	id, gen, flags  uint64
	size, allocated int64
	mode, nlink     uint32
	extents         []extent
	links           []f.Link
}
type dirKey struct {
	parent uint64
	name   string
}
type dirEntry struct {
	location    key
	transaction uint64
	kind        byte
}
type entry struct {
	dirEntry
	index uint64
}
type reference struct {
	parent, child, index uint64
	name                 string
}
type folder struct {
	id uint64
	root
	nodes   map[uint64]*inode
	names   map[dirKey]dirEntry
	indexes map[dirKey]entry
	back    map[reference]bool
}

func number(id uint64) string { return strconv.FormatUint(id, 10) }

func (t *folder) refs(k key, v []byte) error {
	extended := k.typ == 13
	for len(v) > 0 {
		parent := k.offset
		if extended {
			if len(v) < 8 {
				return bad
			}
			parent = u64(v, 0)
			v = v[8:]
		}
		if len(v) < 10 {
			return bad
		}
		n := int(u16(v, 8))
		if n == 0 || n > 255 || n > len(v)-10 {
			return bad
		}
		name := v[10 : 10+n]
		if extended && k.offset != uint64(^crc32.Update(^uint32(parent), castagnoli, name)) {
			return bad
		}
		ref := reference{parent, k.object, u64(v, 0), string(name)}
		if t.back[ref] {
			return bad
		}
		if len(t.back) >= maxNames {
			return f.ErrBudget
		}
		t.back[ref] = true
		v = v[10+n:]
	}
	return nil
}

// Require both directory indexes and the inode reference. Matching names
// alone do not bind a child or a specific subvolume into a recoverable path.
func (t *folder) entries(k key, v []byte) error {
	for len(v) > 0 {
		if len(v) < 30 || u16(v, 25) != 0 {
			return bad
		}
		n := int(u16(v, 27))
		if n == 0 || n > 255 || n > len(v)-30 {
			return bad
		}
		value := dirEntry{parseKey(v), u64(v, 17), v[29]}
		if value.transaction > t.gen {
			return bad
		}
		name := v[30 : 30+n]
		id := dirKey{k.object, string(name)}
		switch k.typ {
		case 84:
			if k.offset != uint64(^crc32.Update(1, castagnoli, name)) {
				return bad
			}
			if _, dup := t.names[id]; dup {
				return bad
			}
			if len(t.names) >= maxNames {
				return f.ErrBudget
			}
			t.names[id] = value
		case 96:
			if _, dup := t.indexes[id]; dup || len(v) != 30+n {
				return bad
			}
			if len(t.indexes) >= maxNames {
				return f.ErrBudget
			}
			t.indexes[id] = entry{value, k.offset}
		}
		v = v[30+n:]
	}
	return nil
}

func (t *folder) visit(k key, x item) error {
	v := x.raw
	switch k.typ {
	case 1:
		if k.offset != 0 || len(v) != 160 {
			return bad
		}
		n := &inode{id: k.object, gen: u64(v, 0), size: int64(u64(v, 16)), allocated: int64(u64(v, 24)), nlink: u32(v, 40), mode: u32(v, 52), flags: u64(v, 64)}
		if n.size < 0 || n.allocated < 0 || n.gen > t.gen || u64(v, 8) > t.gen {
			return bad
		}
		t.nodes[n.id] = n
	case 12, 13:
		return t.refs(k, v)
	case 84, 96:
		return t.entries(k, v)
	case 108:
		n := t.nodes[k.object]
		if n == nil || int64(k.offset) < 0 {
			return bad
		}
		if len(n.extents) >= 32768 {
			return f.ErrBudget
		}
		n.extents = append(n.extents, extent{int64(k.offset), x})
	}
	return nil
}
func (d *disk) loadFolder(ctx context.Context, id uint64) (*folder, error) {
	t := &folder{id: id, root: d.roots[id], nodes: map[uint64]*inode{}, names: map[dirKey]dirEntry{}, indexes: map[dirKey]entry{}, back: map[reference]bool{}}
	if e := d.walk(ctx, id, t.edge, t.visit); e != nil {
		return nil, e
	}
	root := t.nodes[t.dir]
	if root == nil || root.mode&fileType != directory || root.nlink == 0 {
		return nil, bad
	}
	return t, nil
}

type child struct {
	dirKey
	entry
}

func (d *disk) children(t *folder) (map[uint64][]child, error) {
	next := map[uint64][]child{}
	refs := map[uint64]int{}
	for k, i := range t.indexes {
		loc := i.location
		a, match := t.names[k]
		p := t.nodes[k.parent]
		ok := match && a == i.dirEntry && nameOK(k.name) && p != nil && p.nlink != 0 && p.mode&fileType == directory
		if ok {
			switch loc.typ {
			case 1:
				n := t.nodes[loc.object]
				ok = loc.offset == 0 && n != nil && n.nlink > 0 && t.back[reference{k.parent, loc.object, i.index, k.name}]
				if ok {
					switch n.mode & fileType {
					case directory:
						ok = i.kind == 2 && n.id != t.dir
					case regular:
						ok = i.kind == 1
					default:
						continue
					}
				}
			case 132:
				ref, found := d.refs[[2]uint64{t.id, loc.object}]
				ok = found && ref == (rootRef{dir: k.parent, sequence: i.index, name: k.name}) && i.kind == 2 && (loc.offset == d.roots[loc.object].rootKey || loc.offset == ^uint64(0))
			default:
				ok = false
			}
		}
		if !ok {
			continue
		}
		if loc.typ == 1 {
			refs[loc.object]++
		}
		next[k.parent] = append(next[k.parent], child{k, i})
	}
	for _, list := range next {
		slices.SortFunc(list, func(a, b child) int { return cmp.Or(cmp.Compare(a.index, b.index), cmp.Compare(a.name, b.name)) })
	}
	for id, count := range refs {
		if count > int(t.nodes[id].nlink) {
			return nil, bad
		}
	}
	return next, nil
}

type mount struct {
	id     uint64
	prefix names.Path
}
type file struct {
	tree uint64
	root root
	n    *inode
}

func (d *disk) bind(ctx context.Context, t *folder, base names.Path, cost *int) ([]file, []mount, error) {
	byParent, e := d.children(t)
	if e != nil {
		return nil, nil, e
	}
	paths := map[uint64]names.Path{t.dir: base}
	todo := []uint64{t.dir}
	var subs []mount
	for len(todo) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		p := todo[0]
		todo = todo[1:]
		for _, ch := range byParent[p] {
			path, ok := paths[p].Child(ch.name)
			if !ok {
				d.note("path", "withheld", "path exceeds limit or invalid component")
				continue
			}
			*cost += path.Cost()
			if *cost > maxPaths {
				return nil, nil, f.ErrBudget
			}
			if ch.location.typ == 132 {
				subs = append(subs, mount{ch.location.object, path})
				continue
			}
			n := t.nodes[ch.location.object]
			switch n.mode & fileType {
			case directory:
				if _, dup := paths[n.id]; dup {
					return nil, nil, bad
				}
				paths[n.id] = path
				todo = append(todo, n.id)
			case regular:
				if len(n.links) >= 1024 {
					return nil, nil, f.ErrBudget
				}
				n.links = append(n.links, f.Named(f.Link{Parent: number(p), Proven: true, Visibility: f.Visible, Reason: "directory item, index and back-reference agree in selected root"}, path))
			}
		}
	}
	var out []file
	for _, n := range t.nodes {
		if n.nlink == 0 || n.mode&fileType != regular {
			continue
		}
		if len(n.links) != int(n.nlink) {
			d.note("path", "incomplete", fmt.Sprintf("one or more links unproven in tree %d", t.id))
		}
		out = append(out, file{t.id, t.root, n})
	}
	slices.SortFunc(out, func(a, b file) int { return cmp.Compare(a.n.id, b.n.id) })
	return out, subs, nil
}
