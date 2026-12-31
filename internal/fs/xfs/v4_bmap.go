package xfs

import (
	"context"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A V4 BMAP page has sibling pointers but no UUID, CRC or owner field.
// Use these addresses only for exclusions and checked directory queries.
// Children are visited in logical order, validating each level's chain
// and each parent's exact low keys. Pointers are encoded XFS fsblocks.
func (a *v4Census) tree(ctx context.Context, body []byte, count uint32, reserved bool) (int64, error) {
	if len(body) < 20 || count == 0 || int(count) <= len(body)/16 || count > 1<<20 {
		return 0, f.ErrCorrupt
	}
	depth := int(u16(body, 0))
	if depth < 1 || depth > v4MapDepthLimit {
		return 0, f.ErrCorrupt
	}
	guard := f.NewWalkGuard(1 << 16)
	type link struct{ last, next uint64 }
	var links [v4MapDepthLimit]link
	var used, lastEnd int64
	var seen uint32
	const none = math.MaxUint64
	var descend func([]byte, int, int, uint64) error
	descend = func(data []byte, n, height int, key uint64) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		cap := len(data) / 16
		if n < 1 || n > cap {
			return f.ErrCorrupt
		}
		if height == 0 {
			if u64(data, 0)>>9&((1<<54)-1) != key || uint32(n) > count-seen {
				return f.ErrCorrupt
			}
			if a.mapping != nil {
				if !reserved || count > v4DirectoryExtents {
					return f.ErrCorrupt
				}
				a.mapping.records = append(a.mapping.records, data[:n*16]...)
			}
			for i := 0; i < n; i++ {
				x, e := a.d.extent(data[16*i:])
				if e != nil {
					return e
				}
				if x.logical < lastEnd || (reserved && x.unwritten) {
					return f.ErrCorrupt
				}
				lastEnd = x.logical + x.length
				if e = a.add(x.physical, x.length, reserved); e != nil {
					return e
				}
				used += x.length
				seen++
			}
			return nil
		}
		if u64(data, 0) != key {
			return f.ErrCorrupt
		}
		for i := 0; i < n; i++ {
			if e := ctx.Err(); e != nil {
				return e
			}
			low := u64(data, i*8)
			if low >= 1<<54 || i > 0 && low <= u64(data, (i-1)*8) {
				return f.ErrCorrupt
			}
			ptr := u64(data, (cap+i)*8)
			block, e := a.d.physical(ptr, 1)
			if e != nil {
				return e
			}
			if e = guard.Visit(uint64(block)); e != nil {
				return e
			}
			if e = a.add(block, 1, true); e != nil {
				return e
			}
			child, e := a.d.read(ctx, block*a.d.block, a.d.block)
			if e != nil {
				return e
			}
			if a.mapping != nil {
				if e = a.mapping.remember(block*a.d.block, child); e != nil {
					return e
				}
			}
			level := height - 1
			if len(child) < 40 || string(child[:4]) != "BMAP" || int(u16(child, 4)) != level {
				return f.ErrCorrupt
			}
			left, right := u64(child, 8), u64(child, 16)
			l := &links[level]
			if l.last == 0 && left != none || l.last != 0 && (left != l.last || l.next != ptr) {
				return f.ErrCorrupt
			}
			l.last, l.next = ptr, right
			size := int(u16(child, 6))
			if (left != none || right != none) && size < (len(child)-24)/16/2 {
				return f.ErrCorrupt
			}
			used++
			a.pages++
			if e = descend(child[24:], size, level, low); e != nil {
				return e
			}
		}
		return nil
	}
	if e := descend(body[4:], int(u16(body, 2)), depth, u64(body, 4)); e != nil {
		return 0, e
	}
	for _, l := range links[:depth] {
		if l.last == 0 || l.next != none {
			return 0, f.ErrCorrupt
		}
	}
	if seen != count {
		return 0, f.ErrCorrupt
	}
	return used, nil
}
