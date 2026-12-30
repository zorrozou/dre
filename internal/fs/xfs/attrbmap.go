package xfs

import (
	"bytes"
	"context"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The attribute fork can have two independent trees. BMA3 maps its
// logical blocks. Only then can the name index resolve its child pages.
type attrPointer struct {
	low uint64
	fsb uint64
}

// In an inode root the pointer array follows the full key capacity,
// just as on a block with a longer header.
func attrPointers(body []byte, n int) ([]attrPointer, error) {
	capacity := len(body) / 16
	if n <= 0 || n > capacity {
		return nil, f.ErrCorrupt
	}
	out := make([]attrPointer, 0, n)
	for i := 0; i < n; i++ {
		p := attrPointer{u64(body, 8*i), u64(body, 8*(capacity+i))}
		if p.low >= 1<<32 || p.fsb == 0 || p.fsb == math.MaxUint64 || (i > 0 && p.low <= out[i-1].low) {
			return nil, f.ErrCorrupt
		}
		out = append(out, p)
	}
	return out, nil
}

func (d *disk) attrBmap(ctx context.Context, in inode, claimed map[int64]bool) ([]extent, error) {
	a := in.attr
	if a == nil || a.format != btree || a.count == 0 || len(a.raw) < 20 || d.block < 512 {
		return nil, f.ErrCorrupt
	}
	level := int(u16(a.raw, 0))
	if level < 1 || level > 5 || a.count > attrBlockLimit {
		return nil, f.ErrGap
	}
	pages, e := attrPointers(a.raw[4:], int(u16(a.raw, 2)))
	if e != nil || pages[0].low != 0 {
		return nil, f.ErrCorrupt
	}
	var spans []extent
	for ; level > 0; level-- {
		if len(pages) > int(a.count) || len(pages) > attrBlockLimit-len(claimed) {
			return nil, f.ErrCorrupt
		}
		var children []attrPointer
		for i, p := range pages {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			block, e := d.physical(p.fsb, 1)
			if e != nil || block == 0 || d.overlapsLog(block, 1) || claimed[block] {
				return nil, f.ErrCorrupt
			}
			if !d.attrClaim(in.number, 0, block, true) {
				return nil, f.ErrGap
			}
			claimed[block] = true
			off := block * d.block
			b, e := d.read(ctx, off, d.block)
			if e != nil {
				return nil, e
			}
			left, right := uint64(math.MaxUint64), uint64(math.MaxUint64)
			high := uint64(1) << 32
			if i > 0 {
				left = pages[i-1].fsb
			}
			if i+1 < len(pages) {
				right = pages[i+1].fsb
				high = pages[i+1].low
			}
			if len(b) < 72 || string(b[:4]) != "BMA3" || int(u16(b, 4)) != level-1 ||
				u64(b, 8) != left || u64(b, 16) != right || u64(b, 24) != uint64(off/512) ||
				!bytes.Equal(b[40:56], d.meta) || u64(b, 56) != in.number || !checked(b, 64) || u32(b, 68) != 0 {
				return nil, f.ErrCorrupt
			}
			n := int(u16(b, 6))
			body := b[72:]
			if n == 0 || n > len(body)/16 {
				return nil, f.ErrCorrupt
			}
			if level > 1 {
				group, e := attrPointers(body, n)
				if e != nil || group[0].low != p.low || group[n-1].low >= high || len(children)+n > int(a.count) {
					return nil, f.ErrCorrupt
				}
				children = append(children, group...)
				continue
			}
			if n > int(a.count)-len(spans) {
				return nil, f.ErrCorrupt
			}
			for j := 0; j < n; j++ {
				r, e := d.extent(body[16*j:])
				if e != nil || r.unwritten || j == 0 && uint64(r.logical) != p.low || uint64(r.logical+r.length) > high {
					return nil, f.ErrCorrupt
				}
				if k := len(spans); k > 0 && spans[k-1].logical+spans[k-1].length > r.logical {
					return nil, f.ErrCorrupt
				}
				spans = append(spans, r)
			}
		}
		pages = children
	}
	if len(spans) != int(a.count) {
		return nil, f.ErrCorrupt
	}
	return spans, nil
}
