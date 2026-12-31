package xfs

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// AG-relative short-format trees. Check all the cross-links on each
// level, even if a query intersects just one leaf. No record may escape
// a partially read tree.
type agIndexRoot struct{ block, levels, pages uint32 }
type agLevel struct {
	last, next uint32
	started    bool
}
type agIndex struct {
	d       *disk
	id      int64
	root    agIndexRoot
	magic   string
	links   [12]agLevel
	pages   []region
	visited map[uint32]bool
}

func (a *agIndex) page(ctx context.Context, block uint32, level int) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	d := a.d
	local := int64(block)
	first := a.id*d.agblocks + local
	if a.root.levels < 1 || a.root.levels > uint32(len(a.links)) || level < 0 || level >= int(a.root.levels) || a.root.pages < 1 || int64(a.root.pages) > d.agSize(a.id) || len(a.pages) >= int(a.root.pages) || a.visited[block] || local*d.block < 4*d.sector || local >= d.agSize(a.id) || d.overlapsLog(first, 1) {
		return nil, f.ErrCorrupt
	}
	if block != a.root.block {
		if _, reserved := d.groups[a.id].boundary(local, local+1); reserved {
			return nil, f.ErrCorrupt
		}
	}
	if len(a.pages) >= 1<<16 {
		return nil, f.ErrBudget
	}
	if a.visited == nil {
		a.visited = map[uint32]bool{}
	}
	a.visited[block] = true
	b, e := d.read(ctx, first*d.block, d.block)
	if e != nil {
		return nil, e
	}
	if len(b) < 56 || string(b[:4]) != a.magic || int(u16(b, 4)) != level || u64(b, 16) != uint64(first*d.block/512) || !bytes.Equal(b[32:48], d.meta) || int64(u32(b, 48)) != a.id || !checked(b, 52) {
		return nil, f.ErrCorrupt
	}
	left, right := u32(b, 8), u32(b, 12)
	l := &a.links[level]
	if !l.started && left != math.MaxUint32 || l.started && (l.last != left || l.next != block) {
		return nil, f.ErrCorrupt
	}
	*l = agLevel{block, right, true}
	a.pages = append(a.pages, region{local, local + 1})
	return b, nil
}

func (a *agIndex) complete() bool {
	return len(a.pages) == int(a.root.pages) && a.allLinksClosed()
}

func (a *agIndex) allLinksClosed() bool {
	if a.root.levels == 0 || a.root.levels > uint32(len(a.links)) {
		return false
	}
	for _, l := range a.links[:a.root.levels] {
		if !l.started || l.next != math.MaxUint32 {
			return false
		}
	}
	return true
}

const cowFlag uint32 = 1 << 31

type refExtent struct {
	region
	refs uint32
}

func (d *disk) refcounts(ctx context.Context, id int64) ([]refExtent, []region, error) {
	if !d.reflink {
		return nil, nil, nil
	}
	g := &d.groups[id]
	tree := agIndex{d: d, id: id, root: g.refRoot, magic: "R3FC"}
	var entries []refExtent
	var last uint64
	var walk func(uint32, int) (uint32, error)
	walk = func(block uint32, level int) (uint32, error) {
		b, e := tree.page(ctx, block, level)
		if e != nil {
			return 0, e
		}
		n := int(u16(b, 6))
		if n == 0 && (level != 0 || block != tree.root.block) {
			return 0, f.ErrCorrupt
		}
		if level > 0 {
			cap := (len(b) - 56) / 8
			if n > cap {
				return 0, f.ErrCorrupt
			}
			for i := 0; i < n; i++ {
				key := u32(b, 56+4*i)
				pos := u32(b, 56+4*cap+4*i)
				low, e := walk(pos, level-1)
				if e != nil {
					return 0, e
				}
				if low != key {
					return 0, f.ErrCorrupt
				}
			}
			return u32(b, 56), nil
		}
		if n > (len(b)-56)/12 {
			return 0, f.ErrCorrupt
		}
		for i := 0; i < n; i++ {
			p := 56 + 12*i
			key := u32(b, p)
			start, size, count := int64(key&^cowFlag), int64(u32(b, p+4)), u32(b, p+8)
			staging := key&cowFlag != 0
			if uint64(key) < last || size < 1 || start*d.block < 4*d.sector || size > d.agSize(id)-start || start+size > int64(cowFlag) || count == 0 || staging != (count == 1) || d.overlapsLog(id*d.agblocks+start, size) {
				return 0, f.ErrCorrupt
			}
			if len(entries) >= 1<<18 {
				return 0, f.ErrBudget
			}
			entries = append(entries, refExtent{region{start, start + size}, count})
			last = uint64(key) + uint64(size)
		}
		if n == 0 {
			return 0, nil
		}
		return u32(b, 56), nil
	}
	if _, e := walk(tree.root.block, int(tree.root.levels)-1); e != nil {
		return nil, tree.pages, e
	}
	if !tree.complete() {
		return nil, tree.pages, f.ErrCorrupt
	}
	// CoW staging uses a disjoint key space but the same physical disk.
	sort.Slice(entries, func(i, j int) bool { return entries[i].first < entries[j].first })
	sort.Slice(tree.pages, func(i, j int) bool { return tree.pages[i].first < tree.pages[j].first })
	for i, v := range entries {
		if i%512 == 0 {
			if e := ctx.Err(); e != nil {
				return nil, tree.pages, e
			}
		}
		if i != 0 && v.first < entries[i-1].end {
			return nil, tree.pages, f.ErrCorrupt
		}
		p := sort.Search(len(tree.pages), func(i int) bool { return tree.pages[i].end > v.first })
		if p < len(tree.pages) && tree.pages[p].first < v.end {
			return nil, tree.pages, f.ErrCorrupt
		}
		if at, system := g.boundary(v.first, v.end); system || at != v.end {
			return nil, tree.pages, f.ErrCorrupt
		}
	}
	if d.rmap {
		g.pendingRefs = &entries
	}
	return entries, tree.pages, nil
}

// The free-space tree remains an independent observation. A shared or
// CoW block described as free must produce a conflict. When references
// are unavailable, an otherwise-free block becomes unknown.
func (d *disk) reportRefs(ctx context.Context, id int64, q u.Query, w f.Span, emit func(u.Observation) error) error {
	if !d.reflink {
		return nil
	}
	g := &d.groups[id]
	g.normalize()
	entries, pages, e := d.refcounts(ctx, id)
	if e != nil {
		if !isolated(e) {
			return e
		}
		return emit(u.Observation{Span: w, Kind: u.Unknown, Source: fmt.Sprintf("XFS AG %d reference count tree unavailable", id)})
	}
	add := func(r region, k u.Kind, tag string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		span, ok := q.Clip(f.Span{Offset: (id*d.agblocks + r.first) * d.block, Length: (r.end - r.first) * d.block})
		if !ok {
			return nil
		}
		return emit(u.Observation{Span: span, Kind: k, Confirmed: true, Source: tag})
	}
	for _, r := range pages {
		if e = add(r, u.Used, fmt.Sprintf("XFS AG %d reference count tree page", id)); e != nil {
			return e
		}
	}
	for i, x := range entries {
		if i%512 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		if (id*d.agblocks+x.end)*d.block <= w.Offset {
			continue
		}
		if (id*d.agblocks+x.first)*d.block >= w.End() {
			break
		}
		k := u.Shared
		tag := fmt.Sprintf("XFS AG %d refcount %d", id, x.refs)
		if x.refs == 1 {
			k = u.Used
			tag = fmt.Sprintf("XFS AG %d CoW staging", id)
		}
		if e = add(x.region, k, tag); e != nil {
			return e
		}
	}
	return nil
}

// Staging space, tree pages and contradictory free extents must never
// yield file bytes. A healthy shared extent can still belong to a live
// file. Absence of a refcount record says nothing about past ownership.
func (d *disk) protectRefs(ctx context.Context, id int64) error {
	g := &d.groups[id]
	if !d.reflink || !g.spaceOK {
		return nil
	}
	entries, pages, e := d.refcounts(ctx, id)
	g.system = append(g.system, pages...)
	if e != nil {
		if !isolated(e) {
			return e
		}
		g.refUnknown = true
		g.normalize()
		return nil
	}
	for _, p := range pages {
		if free, e := g.unused(p.first); e != nil {
			return e
		} else if free {
			g.refConflict = true
		}
	}
	for j, x := range entries {
		if j%512 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		if x.refs == 1 {
			g.system = append(g.system, x.region)
		} else if d.streamMode == linkTargets || d.streamMode == userAttributes && !d.rmap {
			g.shared = append(g.shared, x.region)
		}
		i := sort.Search(len(g.extents), func(i int) bool { return g.extents[i].end > x.first })
		for ; i < len(g.extents) && g.extents[i].first < x.end; i++ {
			clash := g.extents[i]
			g.refConflict = true
			g.system = append(g.system, region{max(x.first, clash.first), min(x.end, clash.end)})
		}
	}
	if len(g.system) > 1<<21 {
		return f.ErrBudget
	}
	g.normalize()
	return nil
}
