package ext4

import (
	"context"
	"fmt"
	"math/bits"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Transactions in byBlock run from newest (0) to oldest. A query at
// order n can rely only on the observed state in [0,n). A later cycle
// back to the same bit must not erase the first disagreement. The table
// page itself need not have changed during this interval.
type allocationTrail struct {
	maps, descriptors []change
	newest            []byte
	first, last       int
	difference        []uint32
	barrier           int
}

func (a *allocationTrail) observe(order int, bitmap []byte) error {
	if order < 0 || order >= 1<<20 || len(bitmap) == 0 {
		return f.ErrRange
	}
	if a.newest == nil {
		a.first, a.last = order, order
		a.newest = append([]byte(nil), bitmap...)
		a.difference = make([]uint32, len(bitmap)*8)
		return nil
	}
	if len(bitmap) != len(a.newest) || order <= a.last {
		return f.ErrCorrupt
	}
	a.last = order
	for i, b := range bitmap {
		for diff := b ^ a.newest[i]; diff != 0; diff &= diff - 1 {
			k := i*8 + bits.TrailingZeros8(diff)
			if a.difference[k] == 0 {
				a.difference[k] = uint32(order)
			}
		}
	}
	return nil
}

func (a *allocationTrail) agrees(idx int64, order int, used bool) bool {
	if order < 0 || idx < 0 || len(a.newest) > 0 && idx >= int64(len(a.difference)) || a.barrier >= 0 && a.barrier < order {
		return false
	}
	if len(a.newest) == 0 || order <= a.first {
		return true
	}
	if (a.newest[idx/8]&(1<<uint(idx%8)) != 0) != used {
		return false
	}
	at := a.difference[idx]
	return at == 0 || int(at) >= order
}

// The first appearance of a new descriptor matters even when the map
// did not change. Recheck it against the bitmap visible at that commit.
// Advance a group lazily so many files in the same group share reads.
func (s *scanner) stableAllocation(ctx context.Context, h *history, gi, idx int64, order int, used bool) (bool, error) {
	d := s.d
	if !h.pinned || !d.metadata || order == 0 {
		return true, nil
	}
	if order < 0 || order >= len(h.index.Transactions) || gi < 0 || gi >= d.groups || idx < 0 || idx >= d.ipg || d.ipg > d.block*8 {
		return false, f.ErrRange
	}
	if err := h.buildPages(ctx, d.id); err != nil {
		return false, err
	}
	bitmap := uint64(d.groupsData[gi].inodeMap)
	desc := uint64(d.first + 1 + gi*d.descSize/d.block)
	if h.blocked(bitmap, order) || h.blocked(desc, order) {
		return false, nil
	}
	a := h.allocations[gi]
	if a == nil {
		// Retain at most 16 MiB of per-bit state and 128 active groups.
		if h.allocations == nil || len(h.allocations) >= 128 || int64(len(h.allocations)+1)*5*d.ipg > 16<<20 {
			h.allocations = make(map[int64]*allocationTrail)
		}
		a = &allocationTrail{maps: h.byBlock[bitmap], descriptors: h.byBlock[desc], barrier: -1}
		h.allocations[gi] = a
	}
	read := formerFiles{d: d, h: h}
	for a.barrier < 0 {
		if e := ctx.Err(); e != nil {
			return false, e
		}
		next := order
		if len(a.maps) > 0 {
			next = min(next, a.maps[0].order)
		}
		if len(a.descriptors) > 0 {
			next = min(next, a.descriptors[0].order)
		}
		if next >= order {
			break
		}
		b, err := read.bitmap(ctx, gi, h.stamp(next).Order, false)
		if err != nil {
			if isolated(err) {
				a.barrier = next
				break
			}
			return false, err
		}
		if err = a.observe(next, b); err != nil {
			return false, err
		}
		if len(a.maps) > 0 && a.maps[0].order == next {
			a.maps = a.maps[1:]
		}
		if len(a.descriptors) > 0 && a.descriptors[0].order == next {
			a.descriptors = a.descriptors[1:]
		}
	}
	return a.agrees(idx, order, used), nil
}

func allocationIssue(n int64) f.Finding {
	return f.Finding{Check: "committed slot allocation", Result: "unknown", Reason: fmt.Sprintf("inode %d: later allocation changed or could not be confirmed, historical version withheld", n)}
}
