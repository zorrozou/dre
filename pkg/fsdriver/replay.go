package fsdriver

import (
	"cmp"
	"context"
	"slices"
	"sort"
)

// ReplayView overlays verified ranges from immutable, authorized sources.
// It does not decide which records are committed or which ranges survived
// revocation. Each replacement addresses an original member, never an
// earlier replacement. Keep the original Volume for translating file runs.
type ReplayView struct {
	member Member
	table  *AddressMap
	writes []Run
	gaps   bool
}

// Replay builds the logical state of base after applying one disjoint set
// of final writes. Writes use member-relative byte positions. Identity,
// checksums, order, revocation and transaction limits belong to the caller.
// A changed range must have a readable source member and an explanation.
// If a later read hits a gap it stays a gap, even if base would be readable.
func (v Volume) Replay(ctx context.Context, id, base string, writes []Run) (*ReplayView, error) {
	return v.replay(ctx, id, base, writes, false)
}

// ReplayWithGaps is Replay with explicit exclusions. For example, a later
// transaction may have reached home storage with no earlier image left.
// Pass the affected spans as Missing, with a reason and no member or
// physical address. They mask base both during reads and after Translate.
// Changes must be disjoint. Resolve ordering before constructing the view.
func (v Volume) ReplayWithGaps(ctx context.Context, id, base string, changes []Run) (*ReplayView, error) {
	return v.replay(ctx, id, base, changes, true)
}

func (v Volume) replay(ctx context.Context, id, base string, writes []Run, gaps bool) (*ReplayView, error) {
	if ctx == nil {
		return nil, ErrRange
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m, ok := v.Member(base)
	if !ok || m.View == nil || id == "" {
		return nil, ErrRange
	}
	if len(writes) > 65536 {
		return nil, ErrBudget
	}
	ordered := slices.Clone(writes)
	slices.SortFunc(ordered, func(a, b Run) int { return cmp.Compare(a.Offset, b.Offset) })
	bound := Span{Length: m.Size}
	sections := make([]Section, 0, min(len(writes)*2+1, 65536))
	push := func(logical Span, src string, off int64) {
		sections = append(sections, Section{Logical: logical, Columns: []Column{{Member: src, Physical: off, State: Data}}})
	}
	var at int64
	for _, w := range ordered {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if w.Offset < at || w.Reason == "" || !ValidText(w.Reason, 1024) || w.Unit != nil {
			return nil, ErrCorrupt
		}
		if !bound.Contains(w.Span) {
			return nil, ErrRange
		}
		if w.Offset > at {
			push(Span{Offset: at, Length: w.Offset - at}, base, at)
		}
		switch w.State {
		case Data:
			src, ok := v.Member(w.Member)
			if !ok || src.View == nil || !(Span{Length: src.Size}).Contains(Span{Offset: w.Physical, Length: w.Length}) {
				return nil, ErrRange
			}
			push(w.Span, w.Member, w.Physical)
		case Missing:
			if !gaps || w.Member != "" || w.Physical != 0 {
				return nil, ErrCorrupt
			}
			sections = append(sections, Section{Logical: w.Span, Columns: []Column{{State: Missing, Reason: w.Reason}}})
		default:
			return nil, ErrCorrupt
		}
		at = w.End()
		if len(sections) > 65536 {
			return nil, ErrBudget
		}
	}
	if at < m.Size {
		push(Span{Offset: at, Length: m.Size - at}, base, at)
	}
	table, e := v.MapSections(id, bound, sections)
	if e != nil {
		return nil, e
	}
	m.View, m.Version = table, table.Descriptor().Version
	return &ReplayView{member: m, table: table, writes: ordered, gaps: gaps}, nil
}

// Member provides the new read-only view for ordinary metadata walkers.
func (r *ReplayView) Member() Member { return r.member }

// Translate projects a file from the temporary view back to the original
// members. The caller supplies the complete sequence in logical order.
// Translate the physical inputs before constructing any decoded units.
// Missing, unreadable and explicit zero runs retain their original meaning.
func (r *ReplayView) Translate(ctx context.Context, runs []Run) ([]Run, error) {
	if r == nil {
		return nil, ErrRange
	}
	return translateProjection(ctx, r.member.ID, r.table, runs, r.writes, r.gaps)
}

// Both overlays and short captures must return only positions that the
// original volume can address. Apply the same ordering and run limits.
func translateProjection(ctx context.Context, member string, table *AddressMap, runs, writes []Run, allowMissing bool) ([]Run, error) {
	if ctx == nil || table == nil {
		return nil, ErrRange
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(runs) > 32768 {
		return nil, ErrBudget
	}
	out := make([]Run, 0, len(runs))
	var next int64
	for _, a := range runs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if a.Offset != next || !a.Span.Valid() || a.Unit != nil {
			return nil, ErrCorrupt
		}
		next = a.End()
		if len(out) >= 32768 {
			return nil, ErrBudget
		}
		if a.State != Data {
			if a.State != Zero && a.State != Missing && a.State != Unreadable {
				return nil, ErrCorrupt
			}
			b, e := SliceRun(a, a.Span)
			if e != nil {
				return nil, e
			}
			out = append(out, b)
			continue
		}
		if a.Member != member || !ValidText(a.Reason, 2048) {
			return nil, ErrCorrupt
		}
		e := table.Walk(ctx, Span{Offset: a.Physical, Length: a.Length}, func(b Run) error {
			if len(out) >= 32768 {
				return ErrBudget
			}
			switch b.State {
			case Data:
				i := sort.Search(len(writes), func(i int) bool { return writes[i].End() > b.Offset })
				if i < len(writes) && writes[i].Contains(b.Span) {
					b.Reason = writes[i].Reason
				}
			case Missing:
				if !allowMissing {
					return ErrCorrupt
				}
			default:
				return ErrCorrupt
			}
			if a.Reason != "" {
				if b.Reason != "" {
					b.Reason = a.Reason + ", " + b.Reason
				} else {
					b.Reason = a.Reason
				}
			}
			if !ValidText(b.Reason, 2048) {
				return ErrBudget
			}
			b.Offset = a.Offset + (b.Offset - a.Physical)
			out = append(out, b)
			return nil
		})
		if e != nil {
			return nil, e
		}
	}
	return out, nil
}
