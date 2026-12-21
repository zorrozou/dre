package qcow2

import (
	"context"
	"encoding/binary"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// The active, standard L2 format only. Enforce exclusive ownership
// instead of guessing why two entries share a cluster. Internal snapshots,
// compression, extended entries, external data and encryption are excluded.
type table struct {
	header
	host   content.View
	l2     map[int64]int64
	blocks map[int64]uint64
}

func readTable(ctx context.Context, v content.View, b *budget) (*table, error) {
	prefix, e := b.read(ctx, v, 0, 24)
	if e != nil {
		return nil, e
	}
	shift := u32(prefix, 20)
	if u32(prefix, 0) != 0x514649fb || shift < 9 || shift > 21 {
		return nil, c.ErrCorrupt
	}
	first, e := b.read(ctx, v, 0, 1<<shift)
	if e != nil {
		return nil, e
	}
	h, e := parse(first)
	if e != nil {
		return nil, e
	}
	t := &table{header: h, host: v, l2: map[int64]int64{}, blocks: map[int64]uint64{}}
	capacity := v.Descriptor().Read.Length
	unit := h.cluster
	owned := map[int64]bool{0: true}
	reserve := func(off, n int64) error {
		if off < unit || off%unit != 0 || n < 1 || off > capacity-n {
			return c.ErrCorrupt
		}
		for k := int64(0); k < n; k += unit {
			at := (off + k) / unit
			if owned[at] {
				return c.ErrCorrupt
			}
			if b.claims == 0 {
				return c.ErrBudget
			}
			b.claims--
			owned[at] = true
		}
		return nil
	}
	if e = reserve(h.l1, 8*h.l1Count); e != nil {
		return nil, e
	}
	if e = reserve(h.refs, h.refSize); e != nil {
		return nil, e
	}
	refs, e := b.read(ctx, v, h.refs, h.refSize)
	if e != nil {
		return nil, e
	}
	tables := map[int64]int64{}
	for i := 0; i < len(refs); i += 8 {
		ptr := int64(u64(refs, i))
		if ptr == 0 {
			continue
		}
		if e = reserve(ptr, unit); e != nil {
			return nil, e
		}
		tables[int64(i/8)] = ptr
	}
	l1, e := b.read(ctx, v, h.l1, 8*h.l1Count)
	if e != nil {
		return nil, e
	}
	for i := 0; i < len(l1); i += 8 {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		raw := u64(l1, i)
		if raw == 0 {
			continue
		}
		if raw & ^(copied|addr) != 0 || raw&copied == 0 {
			return nil, c.ErrCorrupt
		}
		ptr := int64(raw & addr)
		if e = reserve(ptr, unit); e != nil {
			return nil, e
		}
		t.l2[int64(i/8)] = ptr
		page, e := b.read(ctx, v, ptr, unit)
		if e != nil {
			return nil, e
		}
		for j := 0; j < len(page); j += 8 {
			r := u64(page, j)
			if r == 0 {
				continue
			}
			block := int64(i/8)*(unit/8) + int64(j/8)
			if block > (h.size-1)/unit || r & ^(copied|addr|1) != 0 || h.version == 2 && r&1 != 0 {
				return nil, c.ErrCorrupt
			}
			disk := int64(r & addr)
			if (r&copied != 0) != (disk != 0) {
				return nil, c.ErrCorrupt
			}
			if disk != 0 {
				if e = reserve(disk, unit); e != nil {
					return nil, e
				}
			} else {
				// A zero descriptor also consumes a slot, even without storage.
				if b.claims == 0 {
					return nil, c.ErrBudget
				}
				b.claims--
			}
			t.blocks[block] = r
		}
	}
	// Check the complete reference inventory, including metadata itself.
	// Never infer a free or inherited guest range from an unreadable table.
	for i := 0; i < len(refs)/8; i++ {
		p, ok := tables[int64(i)]
		if !ok {
			continue
		}
		block, e := b.read(ctx, v, p, unit)
		if e != nil {
			return nil, e
		}
		for j := 0; j < len(block); j += 2 {
			ref := binary.BigEndian.Uint16(block[j:])
			if ref == 0 {
				continue
			}
			k := int64(i)*(unit/2) + int64(j/2)
			if ref != 1 || !owned[k] {
				return nil, c.ErrCorrupt
			}
			delete(owned, k)
		}
	}
	if len(owned) > 0 {
		return nil, c.ErrCorrupt
	}
	return t, nil
}
