package xfs

import (
	"bytes"
	"context"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Allocated does not establish that an extent belongs to a regular file.
// Remember positive metadata reservations separately from free space.
// All positions here are local filesystem blocks within one AG.
func (a *ag) noteTree(block int64) {
	a.system = append(a.system, region{block, block + 1})
}

func (a *ag) normalize() {
	a.system = normalizeRegions(a.system)
}

func normalizeRegions(items []region) []region {
	sort.Slice(items, func(i, j int) bool { return items[i].first < items[j].first })
	out := items[:0]
	for _, r := range items {
		if n := len(out); n > 0 && out[n-1].end >= r.first {
			out[n-1].end = max(out[n-1].end, r.end)
		} else {
			out = append(out, r)
		}
	}
	return out
}

// Reserve only physically present parts of sparse 64-inode chunks.
// A set bit describes four absent inode slots, not four absent blocks.
func (a *ag) noteChunk(row chunk, per int64) {
	for i := 0; i < 16; {
		if row.holes&(1<<i) != 0 {
			i++
			continue
		}
		lo := int64(row.first) + int64(4*i)
		for i < 16 && row.holes&(1<<i) == 0 {
			i++
		}
		hi := int64(row.first) + int64(4*i)
		a.system = append(a.system, region{lo / per, (hi + per - 1) / per})
	}
}

// The AGFL is a circular array of blocks held for allocation metadata.
// Unused cells may retain obsolete values and cannot exclude user data.
func (d *disk) freeList(ctx context.Context, index int64, a *ag) error {
	if a.flCount == 0 {
		return nil
	}
	offset := 36
	if d.v4 {
		offset = 0
	}
	cap := (d.sector - int64(offset)) / 4
	if cap <= 0 || a.flCount > cap || a.flFirst >= cap || a.flLast != (a.flFirst+a.flCount-1)%cap {
		return f.ErrCorrupt
	}
	x, e := d.read(ctx, index*d.agblocks*d.block+3*d.sector, d.sector)
	if e != nil {
		return e
	}
	if !d.v4 && (string(x[:4]) != "XAFL" || int64(u32(x, 4)) != index || !bytes.Equal(x[8:24], d.meta) || !checked(x, 32)) {
		return f.ErrCorrupt
	}
	for i := int64(0); i < a.flCount; i++ {
		k := int64(u32(x, offset+4*int((a.flFirst+i)%cap)))
		if k < 1 || k >= d.agSize(index) {
			return f.ErrCorrupt
		}
		a.noteTree(k)
	}
	return nil
}

func (d *disk) reserveGroup(ctx context.Context, index int64) error {
	a := &d.groups[index]
	a.system = append(a.system, region{0, (4*d.sector + d.block - 1) / d.block})
	if a.spaceOK {
		if e := d.freeList(ctx, index, a); e != nil {
			return e
		}
	}
	for i, row := range a.inodes {
		if i%1024 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		a.noteChunk(row, d.inopb)
		if len(a.system) > 1<<20 {
			return f.ErrBudget
		}
	}
	if d.v4 {
		if e := d.checkV4Reservations(index, a); e != nil {
			return e
		}
	}
	a.normalize()
	return nil
}

func (d *disk) protect(ctx context.Context, index int64) error {
	if e := d.reserveGroup(ctx, index); e != nil {
		return e
	}
	if e := d.protectRefs(ctx, index); e != nil {
		return e
	}
	return d.protectReverse(ctx, index)
}

// Return the next point where metadata ownership may change.
func (a *ag) boundary(at, end int64) (int64, bool) {
	return regionBoundary(a.system, at, end)
}
func regionBoundary(items []region, at, end int64) (int64, bool) {
	i := sort.Search(len(items), func(k int) bool { return items[k].end > at })
	if i == len(items) {
		return end, false
	}
	r := items[i]
	if r.first <= at {
		return min(end, r.end), true
	}
	return min(end, r.first), false
}
