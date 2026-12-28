package fsdriver

import "context"

// TruncatedView is an authorized, zero-based prefix followed by an explicit
// gap. It grants no reads beyond the actual member. Declared size and
// alignment must be independently established by the calling driver.
type TruncatedView struct {
	member Member
	table  *AddressMap
}

// Truncated exposes the on-disk address space to existing metadata walkers.
// Call only after checking the volume identity, declared size, and any
// offset arithmetic. A missing middle sector remains a separate source gap.
// No memory or I/O proportional to declared size is needed by this method.
func (v Volume) Truncated(ctx context.Context, id, base string, declared int64) (*TruncatedView, error) {
	if ctx == nil {
		return nil, ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	m, ok := v.Member(base)
	if !ok || m.View == nil || m.Size <= 0 || declared <= m.Size || id == "" {
		return nil, ErrRange
	}
	table, e := v.MapSections(id, Span{Length: declared}, []Section{
		{Logical: Span{Length: m.Size}, Columns: []Column{{Member: base, State: Data}}},
		{Logical: Span{Offset: m.Size, Length: declared - m.Size}, Columns: []Column{{State: Missing, Reason: "truncated member suffix"}}},
	})
	if e != nil {
		return nil, e
	}
	m.Size, m.View, m.Version = declared, table, table.Descriptor().Version
	return &TruncatedView{member: m, table: table}, nil
}

// Member is for read-only metadata walks. Retain the original volume for
// content validation and publication.
func (t *TruncatedView) Member() Member { return t.member }

// Translate splits file data at the exact source byte boundary, even in
// the middle of a sector. The ordered input must cover the file from zero.
// Project physical references before constructing compressed units.
// This does not read data or turn missing addresses into sparse holes.
func (t *TruncatedView) Translate(ctx context.Context, runs []Run) ([]Run, error) {
	if t == nil {
		return nil, ErrRange
	}
	return translateProjection(ctx, t.member.ID, t.table, runs, nil, true)
}
