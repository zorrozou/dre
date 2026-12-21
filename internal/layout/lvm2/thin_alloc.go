package lvm2

import (
	"context"
	"errors"
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
	b "github.com/zorrozou/dre/pkg/btree"
)

// Each 4 KiB allocation page covers 16,320 data blocks. Any non-zero
// two-bit count proves allocation, including a reference-count overflow
// marker. This is not a check of the exact number of sharing devices.
type thinAllocation struct {
	page uint64
	bits []byte
}

func (a thinAllocation) check(block uint64) string {
	if a.bits == nil {
		return "thin allocation page unavailable"
	}
	bit := block % thinBitmapBlocks
	if (a.bits[bit/4]>>(2*(bit%4)))&3 == 0 {
		return "thin mapping references a free data block"
	}
	return ""
}

func (i *thinIndex) allocation(ctx context.Context, runs []thinRun) (map[uint64]thinAllocation, error) {
	used := map[uint64]thinAllocation{}
	for _, r := range runs {
		if r.data < 0 {
			continue
		}
		for page, last := uint64(r.data)/thinBitmapBlocks, (uint64(r.data)+r.hi-r.lo-1)/thinBitmapBlocks; page <= last; page++ {
			used[page] = thinAllocation{}
			if len(used) > 16384 {
				return nil, c.ErrBudget
			}
		}
	}
	if len(used) == 0 {
		return used, nil
	}
	count := (i.proof.DataBlocks-1)/thinBitmapBlocks + 1
	t := i.tree(i.bitmap, 16)
	t.AllowGaps = true
	err := t.Walk(ctx, b.Range[uint64]{End: count}, func(l thinLeaf) error {
		if l.Gap != nil {
			return nil
		}
		for j, k := range l.Keys {
			if _, needed := used[k]; !needed {
				continue
			}
			val := l.Values[j].raw
			n := u64(val, 0)
			if n == 0 || n >= i.proof.MetaBlocks || u32(val, 8) > thinBitmapBlocks || u32(val, 12) > thinBitmapBlocks {
				return fmt.Errorf("%w: invalid thin allocation index", c.ErrCorrupt)
			}
			a := thinAllocation{page: n}
			raw, e := i.page(ctx, n, thinBitmapTag)
			if e == nil {
				a.bits = raw[16:]
			} else if !errors.Is(e, b.ErrUnavailable) {
				return e
			}
			used[k] = a
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if r.data < 0 {
			continue
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		for k := r.lo; k < r.hi; k++ {
			block := uint64(r.data) + k - r.lo
			if used[block/thinBitmapBlocks].check(block) != "" {
				i.proof.Unverified++
			}
		}
	}
	return used, nil
}
