package xfs

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A single leaf holds one sorted hash/address array and one best-free
// length per logical data block. Keep the search bounded independently
// of a damaged size or a leaf at a very large logical address.
const v4LeafOffset int64 = 1 << 35

func (d *disk) v4LeafLocations(in inode) ([]int64, int64, error) {
	size := d.dirBlock
	if size < 512 || size > 65536 || d.block < 512 || size%d.block != 0 || in.size < size || in.size%size != 0 ||
		in.size/size > 256 || in.size > 8<<20 || in.count < 2 || in.count > uint64(len(in.body)/16) {
		return nil, 0, f.ErrGap
	}
	var pages []int64
	for i := 0; i < int(in.count); i++ {
		x, e := d.extent(in.body[16*i:])
		if e != nil || x.unwritten || x.length*d.block%size != 0 {
			return nil, 0, f.ErrCorrupt
		}
		group, start := x.physical/d.agblocks, x.physical%d.agblocks
		if group < 0 || group >= int64(len(d.groups)) {
			return nil, 0, f.ErrCorrupt
		}
		if end, res := d.groups[group].boundary(start, start+x.length); !res || end != start+x.length {
			return nil, 0, f.ErrCorrupt
		}
		if i == int(in.count)-1 {
			if x.logical*d.block != v4LeafOffset || x.length*d.block != size || int64(len(pages))*size != in.size {
				return nil, 0, f.ErrGap
			}
			return pages, x.physical * d.block, nil
		}
		if x.logical*d.block != int64(len(pages))*size || x.length*d.block > in.size-x.logical*d.block {
			return nil, 0, f.ErrGap
		}
		for delta := int64(0); delta < x.length*d.block; delta += size {
			pages = append(pages, x.physical*d.block+delta)
		}
	}
	return nil, 0, f.ErrCorrupt
}

type v4LeafIndex struct {
	ref    f.DirectoryLeaf
	owners []map[int64]uint32
	best   []uint16
	keys   v4Directory
}

// A stale leaf item has a hash but no address. Count hashes globally,
// including still active entries, before considering any old name.
func decodeV4Leaf(ctx context.Context, b []byte, at int64, n int) (v4LeafIndex, error) {
	var empty v4LeafIndex
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if len(b) < 512 || len(b) > 65536 || !pow2(int64(len(b))) || n < 1 || n > 256 || at < 0 ||
		u64(b, 0) != 0 || u16(b, 8) != 0xd2f1 || u16(b, 10) != 0 || int(u32(b, len(b)-4)) != n {
		return empty, f.ErrCorrupt
	}
	count, stale := int(u16(b, 12)), int(u16(b, 14))
	tail := len(b) - 4 - 2*n
	if count < 2 || stale > count-2 || 16+8*count > tail {
		return empty, f.ErrCorrupt
	}
	out := v4LeafIndex{ref: f.DirectoryLeaf{
		Index: f.Span{Offset: at, Length: int64(len(b))}, IndexSHA256: fmt.Sprintf("%x", sha256.Sum256(b)), Pages: n, Entries: count, Stale: stale,
	}, owners: make([]map[int64]uint32, n), best: make([]uint16, n),
		keys: v4Directory{leaves: make(map[uint32]int), stale: make(map[uint32]bool)}}
	if !out.ref.Index.Valid() {
		return empty, f.ErrRange
	}
	for i := range out.owners {
		out.owners[i] = make(map[int64]uint32)
		out.best[i] = u16(b, tail+i*2)
		if int(out.best[i]) > len(b)-16 || out.best[i]%8 != 0 {
			return empty, f.ErrCorrupt
		}
	}
	var last uint32
	for i := 0; i < count; i++ {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return empty, err
			}
		}
		h, addr := u32(b, 16+8*i), int64(u32(b, 20+8*i))*8
		if h < last {
			return empty, f.ErrCorrupt
		}
		last = h
		out.keys.leaves[h]++
		if addr == 0 {
			out.keys.stale[h] = true
			stale--
			continue
		}
		page, slot := addr/int64(len(b)), addr%int64(len(b))
		if page >= int64(n) || slot < 16 || slot > int64(len(b))-16 {
			return empty, f.ErrCorrupt
		}
		if _, exists := out.owners[page][slot]; exists {
			return empty, f.ErrCorrupt
		}
		out.owners[page][slot] = h
	}
	if stale != 0 {
		return empty, f.ErrCorrupt
	}
	return out, nil
}

// The metadata scan is all-or-nothing for one directory. It never
// authorizes a file, or reads the first log cycle or a file payload.
func (c *v4Catalog) leaf(ctx context.Context, in inode, base f.DirectoryPage) ([]f.DirectoryPage, []f.DirectoryEntry, error) {
	d, n := c.d, in.number
	addresses, at, e := d.v4LeafLocations(in)
	if e != nil {
		return nil, nil, e
	}
	if len(addresses) > c.options.Limit {
		return nil, nil, f.ErrBudget
	}
	index, e := d.read(ctx, at, d.dirBlock)
	if e != nil {
		return nil, nil, e
	}
	tree, e := decodeV4Leaf(ctx, index, at, len(addresses))
	if e != nil {
		return nil, nil, e
	}
	var parent uint64
	var pages []f.DirectoryPage
	var out, slack []f.DirectoryEntry
	labels := make(map[string]bool)
	counts := make(map[uint32]int)
	active := make(map[uint64]bool)
	for i, pos := range addresses {
		if e := ctx.Err(); e != nil {
			return nil, nil, e
		}
		raw, e := d.read(ctx, pos, d.dirBlock)
		if e != nil {
			return nil, nil, e
		}
		if string(raw[:4]) != "XD2D" || u16(raw, 6) != tree.best[i] {
			return nil, nil, f.ErrCorrupt
		}
		if i == 0 {
			parent = u64(raw, 32)
			if (parent == n) != (n == d.root) {
				return nil, nil, f.ErrCorrupt
			}
			kind, err := d.catalogKind(ctx, parent)
			if err != nil {
				return nil, nil, err
			}
			if kind != 2 {
				return nil, nil, f.ErrCorrupt
			}
		}
		block, e := d.walkV4Data(ctx, func(offset, length int64) ([]byte, error) {
			if !(f.Span{Length: d.dirBlock}).Contains(f.Span{Offset: offset, Length: length}) {
				return nil, f.ErrRange
			}
			return raw[offset : offset+length], nil
		}, n, parent, raw[:16], d.dirBlock, tree.keys, tree.owners[i], labels, i == 0)
		if e != nil {
			return nil, nil, e
		}
		for _, r := range block.rows {
			active[r.number] = true
		}
		ref := tree.ref
		ref.Ordinal = i
		p := base
		p.Kind, p.Parent, p.Leaf = "leaf-data", v4ID(parent), &ref
		p.Span = f.Span{Offset: pos, Length: d.dirBlock}
		pages = append(pages, p)
		rows, e := c.visible(ctx, in, p, block.rows, n, parent)
		if e != nil {
			return nil, nil, e
		}
		for j := range rows {
			rows[j].Page = i
		}
		out = append(out, rows...)
		hints, e := c.collectSlack(ctx, p, block, raw, counts)
		if e != nil {
			return nil, nil, e
		}
		for j := range hints {
			hints[j].Page = i
		}
		slack = append(slack, hints...)
		if len(out)+len(slack)+len(pages) > 32768 {
			return nil, nil, f.ErrBudget
		}
	}
	hints, e := c.uniqueSlack(slack, counts)
	if e != nil {
		return nil, nil, e
	}
	for _, r := range hints {
		x, err := strconv.ParseUint(r.Object, 10, 64)
		if err != nil {
			return nil, nil, f.ErrCorrupt
		}
		if active[x] {
			c.report.Suppressed++
			continue
		}
		out = append(out, r)
	}
	return pages, out, ctx.Err()
}
