package xfs

import (
	"bytes"
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// beforeRelease is deliberately separate from previous: the extra
// evidence is only valid for a retired slot in a checked realtime layout.
// It cannot authorize an active inode or an unreconciled log preimage.
func (d *disk) beforeRelease(ctx context.Context, now inode, h []inode) (inode, *f.Finding, error) {
	var none inode
	if e := ctx.Err(); e != nil {
		return none, nil, e
	}
	if d.v4 || d.block <= 0 || d.rtUnit <= 1 || !d.rtSpace.spaceOK || d.activeTail != 0 || d.logHead == 0 || now.number == 0 || now.gen == 0 || now.birth == 0 || now.size != 0 || now.count != 0 || len(h) < 3 || h[0].lsn >= d.logHead || h[0].size != 0 || h[0].count != 0 {
		return none, nil, nil
	}
	// Only adjacent observed versions of this same generation are
	// eligible. Stop at the first live record, even if it is unusable.
	limit := h[0].lsn
	for i := 1; i < len(h) && i <= 8; i++ {
		a := h[i]
		if a.number != now.number || a.birth != now.birth || a.gen+1 != now.gen || !a.realtime || a.mode != regular || a.format != extents || a.lsn == 0 || a.lsn >= limit || len(a.body)%16 != 0 || a.count != uint64(len(a.body)/16) {
			return none, nil, nil
		}
		limit = a.lsn
		if a.links == 0 {
			continue
		}
		if i < 2 || a.size <= 0 || a.count == 0 {
			return none, nil, nil
		}
		old, ok := previous(now, []inode{h[0], a})
		if !ok {
			return none, nil, nil
		}
		prior, e := d.fork(ctx, old)
		if e != nil || len(prior) == 0 {
			return none, nil, nil
		}
		if !d.checkedRelease(ctx, h[1:i], old, prior) {
			return none, nil, nil
		}
		proof := &f.Finding{Check: "XFS realtime retirement", Result: "corroborated", Reason: fmt.Sprintf("linked version %016x followed by %d checked inactivation records, final retirement %016x; no length inferred from an unlinked record", old.lsn, i-1, h[0].lsn)}
		return old, proof, nil
	}
	return none, nil, nil
}

// A split retirement can retain a shorter prefix before the empty
// fork is committed. No relocation, gap, flag change or new extent is
// explained by this pattern. The final remainder must be unit-aligned.
func strictExtentPrefix(before, after []extent) bool {
	if len(after) == 0 || len(after) > len(before) {
		return false
	}
	for i, a := range after {
		b := before[i]
		if a.length <= 0 || a.length > b.length || a.logical != b.logical || a.physical != b.physical || a.unwritten != b.unwritten {
			return false
		}
		if i+1 < len(after) && a.length != b.length {
			return false
		}
	}
	return len(after) < len(before) || after[len(after)-1].length < before[len(before)-1].length
}

func (d *disk) completeRealtimeFork(old inode, original []extent) bool {
	if len(original) == 0 || original[0].logical != 0 || original[0].unwritten {
		return false
	}
	var dataEnd int64
	for i, r := range original {
		if i > 0 {
			prev := original[i-1]
			if prev.logical+prev.length != r.logical || prev.physical+prev.length != r.physical || prev.unwritten && !r.unwritten {
				return false
			}
		}
		if !r.unwritten {
			dataEnd = r.logical + r.length
		}
	}
	if dataEnd != (old.size-1)/d.block+1 {
		return false
	}
	return true
}
func (d *disk) checkedRelease(ctx context.Context, steps []inode, old inode, original []extent) bool {
	if !d.completeRealtimeFork(old, original) {
		return false
	}
	prior := original
	cleared := false
	for i := len(steps) - 1; i >= 0; i-- {
		step := steps[i]
		switch {
		case step.size == 0:
			cleared = true
			if step.count == 0 {
				prior = nil
				continue
			}
			remaining, e := d.fork(ctx, step)
			if e != nil || !strictExtentPrefix(prior, remaining) {
				return false
			}
			prior = remaining
		case step.size == old.size && !cleared && step.count == old.count && bytes.Equal(step.body, old.body):
			// The same, still complete fork without any directory links.
		default:
			return false
		}
	}
	return cleared
}
