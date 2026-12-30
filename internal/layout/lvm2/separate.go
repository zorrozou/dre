package lvm2

import (
	"context"
	"fmt"
	"reflect"
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
)

// CheckSeparate verifies the actual read domains of sibling logical volumes
// before any one of them is handed to a filesystem. The caller has already
// established that the PV inputs have disjoint, injective backing mappings.
// A name, LV UUID, or equal transaction number alone cannot do this.
func CheckSeparate(ctx context.Context, inputs []string, proofs []c.LVMAssembly) error {
	return CheckSeparateRows(ctx, inputs, proofs, nil)
}

// CheckSeparateRows additionally requires each claimed column on a
// parity PV to own complete rows. A stripe is measured in the array's
// address space, so include the offset of the PV data area. Partial
// reads within a volume do not change its ownership of these rows.
func CheckSeparateRows(ctx context.Context, inputs []string, proofs []c.LVMAssembly, rows map[string]int64) error {
	if ctx == nil || len(proofs) < 2 || len(inputs) == 0 {
		return c.ErrGrant
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	first := proofs[0]
	g := first.Group
	if g.Status != "consistent" || g.ID == "" || g.Digest == "" || g.ExtentBytes <= 0 ||
		len(g.Issues) != 0 || g.Backup != "" || len(g.Committed) == 0 || first.InventoryDigest == "" {
		return c.ErrIdentity
	}
	// Each PV must resolve to one of the same inputs in *every* proof.
	remain := map[string]bool{}
	for _, id := range inputs {
		if id == "" || remain[id] {
			return c.ErrIdentity
		}
		remain[id] = true
	}
	for id, width := range rows {
		if !remain[id] || width <= 0 {
			return c.ErrGrant
		}
	}
	physical := map[string]c.LVMPhysical{}
	ids := map[string]bool{}
	for _, p := range g.PVs {
		size, e := mul(p.Extents, g.ExtentBytes)
		if e != nil || !(c.Span{Offset: p.Start, Length: size}).Valid() || p.ID == "" || p.Name == "" ||
			ids[p.ID] || physical[p.Name].ID != "" || !remain[p.Input] || p.Reason != "" {
			return c.ErrIdentity
		}
		delete(remain, p.Input)
		ids[p.ID] = true
		physical[p.Name] = p
	}
	if len(remain) != 0 {
		return c.ErrIdentity
	}
	lvs := map[string]c.LVMVolume{}
	ids = map[string]bool{}
	for _, lv := range g.LVs {
		if lv.ID == "" || lv.Name == "" || ids[lv.ID] || lvs[lv.Name].ID != "" {
			return c.ErrIdentity
		}
		ids[lv.ID] = true
		lvs[lv.Name] = lv
	}
	claims := map[string][]c.Span{}
	for _, p := range proofs {
		if err := ctx.Err(); err != nil {
			return err
		}
		lv, ok := lvs[p.LV]
		if !ok || p.ID != lv.ID || lv.Size != p.Length || p.Length <= 0 || !lv.Visible || len(lv.Issues) != 0 ||
			p.InventoryDigest != first.InventoryDigest || !reflect.DeepEqual(p.Group, g) {
			return c.ErrIdentity
		}
		delete(lvs, p.LV)
		if p.Selection != "committed" || p.Snapshot != nil || p.Thin != nil || len(p.Issues) > 0 {
			return c.ErrGrant
		}
		var cursor int64
		for _, s := range lv.Segments {
			if err := ctx.Err(); err != nil {
				return err
			}
			width := int64(len(s.Columns))
			if s.Kind != "striped" || width < 1 || !s.Valid() || s.Offset != cursor || s.Length%width != 0 {
				return c.ErrGrant
			}
			cursor = s.End()
			length := s.Length / width
			if length%g.ExtentBytes != 0 || width == 1 && s.Unit != 0 ||
				width > 1 && (s.Unit <= 0 || s.Unit&(s.Unit-1) != 0 || length%s.Unit != 0) {
				return c.ErrRange
			}
			for _, col := range s.Columns {
				pv, ok := physical[col.PV]
				if !ok || col.Start < 0 || col.Start > pv.Extents-length/g.ExtentBytes {
					return c.ErrRange
				}
				// Safe after the whole PV data area passed the overflow
				// check and the column was bounded by that area.
				off := pv.Start + col.Start*g.ExtentBytes
				if width := rows[pv.Input]; width != 0 && (off%width != 0 || length%width != 0) {
					return fmt.Errorf("%w: sibling LV column splits a parity row", c.ErrGrant)
				}
				claims[pv.Input] = append(claims[pv.Input], c.Span{Offset: off, Length: length})
			}
		}
		if cursor != p.Length {
			return c.ErrIdentity
		}
	}
	for _, ranges := range claims {
		if err := ctx.Err(); err != nil {
			return err
		}
		sort.Slice(ranges, func(i, j int) bool { return ranges[i].Offset < ranges[j].Offset })
		for i := 1; i < len(ranges); i++ {
			if ranges[i].Offset < ranges[i-1].End() {
				return fmt.Errorf("%w: overlapping sibling PV ranges", c.ErrGrant)
			}
		}
	}
	return ctx.Err()
}
