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

type v4LeafIndex struct {
	node   *f.DirectoryNode
	ref    f.DirectoryLeaf
	owners []map[int64]uint32
	best   []uint16
	keys   v4Directory
}

// A stale leaf item has a hash but no address. Count hashes globally,
// including still active entries, before considering any old name.
func mappedV4Pages(data []int64) int {
	n := 0
	for _, at := range data {
		if at > 0 {
			n++
		}
	}
	return n
}

func decodeV4Leaf(ctx context.Context, b []byte, at int64, data []int64) (v4LeafIndex, error) {
	n := len(data)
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
	out, e := startV4Leaf(b, at, data, b, tail)
	if e != nil {
		return empty, e
	}
	if e = out.appendV4Leaf(ctx, b, count, stale); e != nil {
		return empty, e
	}
	return out, ctx.Err()
}

func startV4Leaf(b []byte, at int64, data []int64, free []byte, tail int) (v4LeafIndex, error) {
	n := len(data)
	if n < 1 || n > v4DirectoryPages || data[0] <= 0 || data[n-1] <= 0 || tail < 0 || tail > len(free)-2*n {
		return v4LeafIndex{}, f.ErrCorrupt
	}
	var empty v4LeafIndex
	out := v4LeafIndex{ref: f.DirectoryLeaf{
		Index: f.Span{Offset: at, Length: int64(len(b))}, IndexSHA256: fmt.Sprintf("%x", sha256.Sum256(b)), Pages: n,
	}, owners: make([]map[int64]uint32, n), best: make([]uint16, n),
		keys: v4Directory{leaves: make(map[uint32]int), stale: make(map[uint32]bool)}}
	if !out.ref.Index.Valid() {
		return empty, f.ErrRange
	}
	for i := range out.owners {
		out.best[i] = u16(free, tail+i*2)
		if data[i] == 0 {
			if out.best[i] != 0xffff {
				return empty, f.ErrCorrupt
			}
			out.ref.LogicalPages = n
			out.ref.Pages--
			continue
		}
		if data[i] < 0 {
			return empty, f.ErrCorrupt
		}
		out.owners[i] = make(map[int64]uint32)
		if int(out.best[i]) > len(b)-16 || out.best[i]%8 != 0 {
			return empty, f.ErrCorrupt
		}
	}
	return out, nil
}

// Accumulate addresses and hash multiplicity across sibling pages.
func (out *v4LeafIndex) appendV4Leaf(ctx context.Context, b []byte, count, stale int) error {
	out.ref.Entries += count
	out.ref.Stale += stale
	var last uint32
	for i := 0; i < count; i++ {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		h, addr := u32(b, 16+8*i), int64(u32(b, 20+8*i))*8
		if h < last {
			return f.ErrCorrupt
		}
		last = h
		out.keys.leaves[h]++
		if addr == 0 {
			out.keys.stale[h] = true
			stale--
			continue
		}
		page, slot := addr/int64(len(b)), addr%int64(len(b))
		if page >= int64(len(out.owners)) || out.owners[page] == nil || slot < 16 || slot > int64(len(b))-16 {
			return f.ErrCorrupt
		}
		if _, exists := out.owners[page][slot]; exists {
			return f.ErrCorrupt
		}
		out.owners[page][slot] = h
	}
	if stale != 0 {
		return f.ErrCorrupt
	}
	return nil
}

// The metadata scan is all-or-nothing for one directory. It never
// authorizes a file, or reads the first log cycle or a file payload.
func (c *v4Catalog) leaf(ctx context.Context, in inode, base f.DirectoryPage) ([]f.DirectoryPage, []f.DirectoryEntry, error) {
	d, n := c.d, in.number
	m, e := d.v4DirectoryBlocks(in)
	if e != nil {
		return nil, nil, e
	}
	addresses, at := m.data, m.root
	cost := mappedV4Pages(addresses)
	if m.free != 0 {
		cost += len(m.children) + 1 + len(m.moreFree)
	}
	if cost > c.options.Limit {
		return nil, nil, f.ErrBudget
	}
	index, e := d.read(ctx, at, d.dirBlock)
	if e != nil {
		return nil, nil, e
	}
	var tree v4LeafIndex
	if m.free != 0 {
		tree, e = decodeV4Node(ctx, m, d.block, index, func(p int64) ([]byte, error) { return d.read(ctx, p, d.dirBlock) })
	} else {
		tree, e = decodeV4Leaf(ctx, index, at, addresses)
	}
	if e != nil {
		return nil, nil, e
	}
	// A newly supported directory may be larger than an entire
	// directory report. Still corroborate all addresses, and preserve
	// the verified slack hints and the names from smaller directories.
	// A lower operator budget never causes a silent reduction.
	show := *c
	live := tree.ref.Entries - tree.ref.Stale - 2
	omit := show.options.IncludeLive && tree.ref.Entries > 32768 && live+cost > 32768
	var parents map[string]v4FolderLink
	if omit {
		parents = make(map[string]v4FolderLink)
		show.options.IncludeLive = false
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
		if pos == 0 {
			continue
		}
		reportPage := len(pages)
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
		if i == 0 {
			p.Node = tree.node
		}
		p.Kind, p.Parent, p.Leaf = "leaf-data", v4ID(parent), &ref
		p.Span = f.Span{Offset: pos, Length: d.dirBlock}
		pages = append(pages, p)
		rows, e := show.visible(ctx, in, p, block.rows, n, parent)
		if e != nil {
			return nil, nil, e
		}
		for j := range rows {
			rows[j].Page = reportPage
		}
		if omit && c.links != nil {
			c.links.collect(d, len(c.report.Pages)+reportPage, p, block.rows, parents)
		}
		out = append(out, rows...)
		hints, e := c.collectSlack(ctx, p, block, raw, counts)
		if e != nil {
			return nil, nil, e
		}
		for j := range hints {
			hints[j].Page = reportPage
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
	if omit {
		if c.links != nil {
			c.links.stage(v4ID(n), len(c.report.Issues), live, parents)
		}
		c.report.Suppressed += int64(live)
		c.note(fmt.Sprintf("inode %d exceeds the directory report capacity, %d live names withheld, deleted-name observations only", n, live))
	}
	return pages, out, ctx.Err()
}
