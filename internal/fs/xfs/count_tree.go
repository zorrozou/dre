package xfs

import (
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The two V5 space trees have different orders, split points and levels.
// The ordinary diagnostic path can still use the block-order tree alone.
// For scoped discovery require two complete and matching enumerations.
func (d *disk) verifiedSpace(ctx context.Context, id int64) error {
	if d.v4 {
		return f.ErrRange
	}
	h, e := d.header(ctx, id, true)
	if e != nil {
		return e
	}
	size := d.agSize(id)
	var free int64
	var rows []region
	bno, e := d.walkSpaceIndex(ctx, id, h, false, func(r region) error {
		if len(rows) > 0 && r.first < rows[len(rows)-1].end {
			return f.ErrCorrupt
		}
		if len(rows) >= 1<<20 {
			return f.ErrBudget
		}
		rows = append(rows, r)
		free += r.end - r.first
		return nil
	})
	if e != nil {
		return e
	}
	if free != int64(u32(h, 52)) {
		return f.ErrCorrupt
	}
	want := slices.Clone(rows)
	slices.SortFunc(want, byLength)
	var longest int64
	i := 0
	cnt, e := d.walkSpaceIndex(ctx, id, h, true, func(r region) error {
		if i >= len(want) || r != want[i] {
			return f.ErrCorrupt
		}
		i++
		longest = r.end - r.first
		return nil
	})
	if e != nil {
		return e
	}
	if i != len(want) || longest != int64(u32(h, 56)) {
		return f.ErrCorrupt
	}
	// The reverse mapping tree can also consume AG allocation blocks.
	// Only use the exact two-tree count when it is absent.
	n := int64(len(bno) + len(cnt) - 2)
	allocated := int64(u32(h, 60))
	if allocated < n || allocated > size || !d.rmap && allocated != n {
		return f.ErrCorrupt
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	a := &d.groups[id]
	d.noteSpaceRoots(id, h)
	a.system = append(a.system, bno[1:]...)
	a.system = append(a.system, cnt[1:]...)
	a.extents = rows
	a.spaceOK = true
	return nil
}

func (d *disk) walkSpaceIndex(ctx context.Context, id int64, h []byte, byCount bool, add func(region) error) ([]region, error) {
	magic, offset := "AB3B", 0
	if byCount {
		magic, offset = "AB3C", 4
	}
	size := d.agSize(id)
	// AGF records an aggregate count rather than an exact page count
	// per tree. Use the AG size as the physical limit. agIndex also
	// caps traversal and verifies page identity, CRC and sibling links.
	root := agIndexRoot{block: u32(h, 16+offset), levels: u32(h, 28+offset), pages: uint32(min(size, 1<<17))}
	tree := agIndex{d: d, id: id, root: root, magic: magic}
	var walk func(uint32, int, []byte) error
	walk = func(block uint32, level int, low []byte) error {
		b, e := tree.page(ctx, block, level)
		if e != nil {
			return e
		}
		n := int(u16(b, 6))
		width := 8
		if level > 0 {
			width = 12
		}
		cap := (len(b) - 56) / width
		if n > cap || level > 0 && n == 0 {
			return f.ErrCorrupt
		}
		if low != nil {
			// The start tree orders only on the first component. Its second
			// field is not needed to route a lookup.
			if n < cap/2 || n == 0 || u32(b, 56) != u32(low, 0) || byCount && u32(b, 60) != u32(low, 4) {
				return f.ErrCorrupt
			}
		}
		for i := 0; i < n; i++ {
			if i%512 == 0 {
				if e = ctx.Err(); e != nil {
					return e
				}
			}
			at := 56 + 8*i
			if level > 0 {
				if e = walk(u32(b, 56+8*cap+4*i), level-1, b[at:at+8]); e != nil {
					return e
				}
				continue
			}
			first, length := int64(u32(b, at)), int64(u32(b, at+4))
			if first < 1 || length < 1 || length > size-first {
				return f.ErrCorrupt
			}
			if e = add(region{first, first + length}); e != nil {
				return e
			}
		}
		return nil
	}
	if e := walk(root.block, int(root.levels)-1, nil); e != nil {
		return nil, e
	}
	if !tree.allLinksClosed() {
		return nil, f.ErrCorrupt
	}
	return tree.pages, ctx.Err()
}
