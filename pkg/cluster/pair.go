package cluster

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// PairTable uses an authoritative one-bit table to select exactly one of
// two physical pages. The other page can represent a different checkpoint.
// Equal-length groups are arranged [A0,B0,A1,B1,...] in the data area.
type PairTable struct {
	selectors    *Table
	area         f.Span
	unit         int64
	pages, group uint64
}

// PairPage is the selected address and the exact basis for the choice.
// Bit is counted from the selector byte in its declared packing order.
type PairPage struct {
	Index           uint64
	Copy            uint8
	Bytes, Selector f.Span
	Bit             int
}

// NewPairTable binds selectors for a checkpoint. Area must be wholly
// contained in a single authorized member view. A group of 1 interleaves
// two versions per page. A group as large as the logical table places the
// entire first copy before the second.
func NewPairTable(v f.View, area f.Span, pageBytes int64, groupPages uint64, bits *Table) (*PairTable, error) {
	if v == nil || !v.Descriptor().Read.Contains(area) || pageBytes <= 0 || area.Length%pageBytes != 0 || groupPages == 0 || bits == nil || bits.width != 1 {
		return nil, f.ErrRange
	}
	total := uint64(area.Length / pageBytes)
	pages := total / 2
	if total%2 != 0 || pages == 0 || pages%groupPages != 0 {
		return nil, f.ErrRange
	}
	if _, _, err := bits.Field(pages - 1); err != nil {
		return nil, err
	}
	return &PairTable{selectors: bits, area: area, unit: pageBytes, pages: pages, group: groupPages}, nil
}

// Select does not read the target page and never substitutes an inactive
// page when the control bit or selected input is missing.
func (t *PairTable) Select(ctx context.Context, index uint64) (PairPage, error) {
	var out PairPage
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if t == nil || index >= t.pages {
		return out, f.ErrRange
	}
	loc, bit, e := t.selectors.Field(index)
	if e != nil {
		return out, e
	}
	pick, e := t.selectors.At(ctx, index)
	if e != nil {
		return out, e
	}
	if pick > 1 {
		return out, f.ErrCorrupt
	}
	physical := (index/t.group*2+pick)*t.group + index%t.group
	w, e := f.Block(t.area, physical, 1, t.unit)
	if e != nil {
		return out, e
	}
	return PairPage{Index: index, Copy: uint8(pick), Bytes: w, Selector: loc, Bit: bit}, nil
}
