package xfs

import (
	"context"
	"fmt"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Keep the union for free-space queries, but retain different file and
// logical positions for allocated data. All positions are AG-relative.
type ownerTable struct {
	occupied   []region
	inodes     []region
	file, tree []reverseExtent
	attributes []reverseExtent
}

func (o *ownerTable) cost() int {
	if o == nil {
		return 0
	}
	return len(o.attributes) + len(o.inodes) + len(o.occupied) + len(o.file) + len(o.tree)
}

func (d *disk) protectReverse(ctx context.Context, id int64) error {
	g := &d.groups[id]
	if !d.rmap || !g.spaceOK {
		return nil
	}
	rows, pages, e := d.reverseMap(ctx, id)
	if e != nil {
		g.pendingRefs = nil
	}
	g.system = append(g.system, pages...)
	if e != nil {
		if !isolated(e) {
			return e
		}
		g.mapUnknown = true
		g.normalize()
		return nil
	}
	if e = g.compareRefs(ctx, rows); e != nil {
		return e
	}
	var o ownerTable
	if d.streamMode == userAttributes {
		// Keep attribute mappings only when they do not overlap an
		// independently known metadata page. They remain reserved
		// against file reads below. Reverse records are in block order.
		g.normalize()
		for i, r := range rows {
			if i%512 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			if r.owner >= 1<<63 || r.offset&(treeMap|attrMap) != attrMap {
				continue
			}
			if end, system := g.boundary(r.first, r.end); !system && end == r.end {
				o.attributes = append(o.attributes, r)
			}
		}
	}
	// The physical order allows the union to be built even for a
	// long shared extent covering many shorter runs.
	for j, r := range rows {
		if j%512 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		if r.owner == inodeChunkOwner {
			o.inodes = append(o.inodes, r.region)
		}
		n := len(o.occupied)
		if n > 0 && r.first <= o.occupied[n-1].end {
			o.occupied[n-1].end = max(o.occupied[n-1].end, r.end)
		} else {
			o.occupied = append(o.occupied, r.region)
		}
		if r.owner < 1<<63 && r.offset&attrMap == 0 {
			if r.offset&treeMap != 0 {
				o.tree = append(o.tree, r)
			} else {
				o.file = append(o.file, r)
				continue
			}
		}
		g.system = append(g.system, r.region)
	}
	if len(g.system) > 1<<21 {
		return f.ErrBudget
	}
	g.normalize()
	// logicalOwners already proved disjoint offsets for each fork.
	sort.Slice(o.file, func(i, j int) bool {
		a, b := o.file[i], o.file[j]
		if a.owner != b.owner {
			return a.owner < b.owner
		}
		return a.offset&ownerOffset < b.offset&ownerOffset
	})
	for j, r := range g.extents {
		if j%512 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		if end, clear := o.free(r.first, r.end); !clear || end != r.end {
			g.mapConflict = true
			break
		}
	}
	g.owners = &o
	return ctx.Err()
}

// Return the maximal prefix with a single decision. For a deleted
// object even a matching inode number could refer to a new generation.
func (o *ownerTable) free(at, end int64) (int64, bool) {
	if o == nil {
		return end, true
	}
	i := sort.Search(len(o.occupied), func(i int) bool { return o.occupied[i].end > at })
	if i == len(o.occupied) {
		return end, true
	}
	r := o.occupied[i]
	if r.first > at {
		return min(end, r.first), true
	}
	return min(end, r.end), false
}

func (o *ownerTable) matches(ino uint64, logical, at, end int64, unwritten bool) (int64, bool) {
	if o == nil {
		return end, true
	}
	i := sort.Search(len(o.file), func(i int) bool {
		r := o.file[i]
		if r.owner != ino {
			return r.owner > ino
		}
		return int64(r.offset&ownerOffset)+(r.end-r.first) > logical
	})
	if i == len(o.file) || o.file[i].owner != ino {
		return end, false
	}
	r := o.file[i]
	start := int64(r.offset & ownerOffset)
	if start > logical {
		return min(end, at+start-logical), false
	}
	delta := logical - start
	return min(end, at+(r.end-r.first)-delta), r.first+delta == at && (r.offset&unwrittenMap != 0) == unwritten
}

func (o *ownerTable) ownsTree(ino uint64, at int64) bool {
	if o == nil {
		return true
	}
	i := sort.Search(len(o.tree), func(i int) bool { return o.tree[i].end > at })
	return i < len(o.tree) && o.tree[i].first <= at && o.tree[i].owner == ino
}

func (g *ag) permits(ino uint64, deleted bool, span extent, first, at, stop int64) (int64, bool) {
	if deleted {
		if g.mapUnknown {
			return stop, false
		}
		return g.owners.free(at, stop)
	}
	return g.owners.matches(ino, span.logical+(at-first), at, stop, span.unwritten)
}

// State only what is supported for the data bytes that survived all
// allocation and history filters. A free block has no current owner,
// but this fact cannot prove its historical contents or generation.
func (d *disk) ownerFinding(in inode, deleted bool, runs []f.Run) (f.Finding, bool) {
	if !d.rmap || in.realtime {
		return f.Finding{}, false
	}
	var checked, unconfirmed int64
	for _, run := range runs {
		if run.State != f.Data {
			continue
		}
		id := run.Physical / d.block / d.agblocks
		if d.groups[id].owners == nil {
			unconfirmed += run.Length
		} else {
			checked += run.Length
		}
	}
	note := f.Finding{Check: "XFS reverse mapping", Result: "corroborated"}
	if checked+unconfirmed == 0 {
		return f.Finding{}, false
	}
	if deleted {
		note.Reason = fmt.Sprintf("no current reverse claim on %d readable data bytes, previous contents not established", checked)
	} else {
		note.Reason = fmt.Sprintf("current inode %d and logical offsets match on %d readable data bytes", in.number, checked)
	}
	if unconfirmed > 0 {
		note.Result = "incomplete"
		note.Reason += fmt.Sprintf(", reverse check unavailable for %d bytes", unconfirmed)
	}
	return note, true
}
