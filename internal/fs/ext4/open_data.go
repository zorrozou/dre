package ext4

import (
	"bytes"
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Extent data itself need not be journalled. Prove only which allocation
// covered the final observed size. The caller still checks current ownership,
// later reuse, gaps and authorization when mapping and exporting those bytes.
func editCore(v inode) bool {
	b := v.bytes
	return v.kind == modeFile && v.flags == extentFlag && len(b) >= 160 && u16(b, 128) >= 32 && int(u16(b, 128)) <= len(b)-128 &&
		u32(b, 104) == 0 && u16(b, 118) == 0 && u16(b, 116) == 0 && u16(b, 40) == 0xf30a &&
		u16(b, 44) == 4 && u16(b, 46) == 0 && u32(b, 48) == 0
}

// The root contains one written extent beginning at logical byte zero.
// Reject sparse gaps, unwritten reservations, extra capacity and external
// trees here. The ordinary mapper remains responsible for those layouts.
func editSpan(v inode, block int64) (start, count int64, ok bool) {
	if !editCore(v) || u16(v.bytes, 42) != 1 || u32(v.bytes, 52) != 0 || v.size <= 0 || block < 1024 || block > 65536 || block&(block-1) != 0 {
		return 0, 0, false
	}
	b := v.bytes
	count = int64(u16(b, 56))
	start = int64(u32(b, 60)) | int64(u16(b, 58))<<32
	if start == 0 || count == 0 || count > 32768 || count != (v.size-1)/block+1 || int64(u32(b, 28)) != count*(block/512) {
		return 0, 0, false
	}
	return start, count, true
}

func blockProgress(a, b inode) bool {
	if !editCore(a) || !editCore(b) || !sameEditIdentity(a, b) || a.links != 0 || b.links != 0 || a.dtime != b.dtime {
		return false
	}
	x, y := changeCounter(a.bytes), changeCounter(b.bytes)
	if y <= x || !newerModTime(a.bytes, b.bytes) {
		return false
	}
	// When a write and truncate share one commit, accept a second version
	// step only for an actual reduction by whole blocks. verifyOpenBlocks
	// requires that commit's independently checksummed bitmap for the drop.
	return y-x == 1 || y-x == 2 && a.size > b.size && u16(a.bytes, 56) > u16(b.bytes, 56)
}

func (o *closedOrphan) groupedDecrease() bool {
	for i := 1; i < len(o.revisions); i++ {
		x := changeCounter(o.revisions[i-1].in.bytes)
		y := changeCounter(o.revisions[i].in.bytes)
		if x > y && x-y == 2 {
			return true
		}
	}
	return false
}

func (o *closedOrphan) observeData(now, older inode, order int) bool {
	if len(o.revisions) == 0 {
		if order != o.latest || now.size != 0 && now.size != older.size || !sameUnlinkedFile(o.last, older) {
			return false
		}
	} else {
		more := o.revisions[len(o.revisions)-1]
		if more.order >= order {
			return false
		}
		if !sameUnlinkedFile(more.in, older) {
			if now.size != 0 || !blockProgress(older, more.in) {
				return false
			}
			o.edits++
		}
	}
	o.revisions = append(o.revisions, openRevision{older, order})
	return true
}

func (o *closedOrphan) confirmData(live, now inode) bool {
	if len(o.revisions) < 2 || !editCore(live) || !editCore(now) || !editCore(o.last) ||
		live.links == 0 || now.links != 0 || now.size != 0 || now.dtime == 0 ||
		!sameEditIdentity(live, now) || u16(now.bytes, 42) != 0 || u32(now.bytes, 28) != 0 ||
		!bytes.Equal(now.bytes[52:64], make([]byte, 12)) || changeCounter(now.bytes) != changeCounter(o.last.bytes) ||
		!sameUnlinkedFile(live, o.revisions[len(o.revisions)-1].in) {
		return false
	}
	prev := live
	growth, shrink := false, false
	for i := len(o.revisions) - 1; i >= 0; i-- {
		v := o.revisions[i].in
		if !editCore(v) || !sameEditIdentity(live, v) || v.links != 0 {
			return false
		}
		if sameUnlinkedFile(prev, v) {
			if changeCounter(prev.bytes) != changeCounter(v.bytes) {
				return false
			}
		} else if !blockProgress(prev, v) {
			return false
		}
		growth = growth || v.size > prev.size
		shrink = shrink || v.size < prev.size
		if growth && shrink {
			return false
		}
		prev = v
	}
	return true
}

// Trace one continuous physical prefix. Verify the entire largest span
// (including later extensions or dropped suffixes) at every transaction,
// with an exact bitmap whenever the set of owned blocks changes.
func (o *closedOrphan) verifyOpenBlocks(ctx context.Context, d *disk, h *history, live inode, order int) error {
	start, first, ok := editSpan(live, d.block)
	if !ok || d.bpg <= 0 || start < d.first {
		return f.ErrCorrupt
	}
	largest := first
	for _, r := range o.revisions {
		at, n, ok := editSpan(r.in, d.block)
		if !ok || at != start {
			return f.ErrCorrupt
		}
		largest = max(largest, n)
	}
	group, idx := (start-d.first)/d.bpg, (start-d.first)%d.bpg
	if start > d.blocks-largest || idx > d.bpg-largest {
		return f.ErrCorrupt
	}
	for b := start; b < start+largest; b++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.metadataBlock(b) {
			return f.ErrCorrupt
		}
	}
	previous := first
	for t := order; t >= o.release; t-- {
		length := first
		if t == o.release {
			length = 0
		} else if t <= o.unlink {
			_, length, ok = editSpan(o.atOrder(t), d.block)
			if !ok {
				return f.ErrCorrupt
			}
		}
		p := closeProof{d, h, t, o}
		mask, e := p.allocationPage(ctx, group, false, previous != length)
		if e != nil {
			return e
		}
		for i := int64(0); i < largest; i++ {
			id := idx + i
			if (mask[id/8]&(1<<uint(id%8)) != 0) != (i < length) {
				return f.ErrGap
			}
		}
		previous = length
	}
	return nil
}
