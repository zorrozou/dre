package fsdriver

import (
	"cmp"
	"context"
	"slices"
)

// PartRef is one entry from a verified extent list or continuation index.
// Source must identify a unique part (including its generation and slot,
// when applicable). Span uses absolute logical offsets within a single fork
// or stream, before cropping to file size or interpreting compression units.
type PartRef struct {
	Source string
	Span   Span
}

// Part is obtained independently from the referenced record. Check the
// record's format-specific ownership, generation, checksum and allocation
// before returning it. Run offsets are absolute in the same space as Ref.
type Part struct {
	Owner Key
	Ref   PartRef
	Runs  []Run
}

// JoinParts resolves a bounded list in logical order. An unlisted interval
// or an exact ErrGap from load becomes Missing. Sparse zero bytes require
// positive evidence from the driver. Duplicates, overlapping declarations,
// changed identities and incomplete successful replies reject the entire
// assembly. Callers must separately validate physical ranges via Volume.Map
// or MapObject, and handle any transformation over the assembled runs.
func JoinParts(ctx context.Context, owner Key, whole Span, refs []PartRef, load func(context.Context, PartRef) (Part, error)) ([]Run, error) {
	if ctx == nil || load == nil || !whole.Valid() || owner.Volume == "" || owner.Object == "" {
		return nil, ErrRange
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, field := range []string{owner.StorageVersion, owner.Volume, owner.Tree, owner.Snapshot, owner.Object, owner.Generation, owner.Stream} {
		if !ValidText(field, 1024) {
			return nil, ErrRange
		}
	}
	const limit = 32768
	if len(refs) > limit {
		return nil, ErrBudget
	}
	refs = slices.Clone(refs)
	seen := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if ref.Source == "" || !ValidText(ref.Source, 1024) || !whole.Contains(ref.Span) {
			return nil, ErrRange
		}
		if _, exists := seen[ref.Source]; exists {
			return nil, ErrCorrupt
		}
		seen[ref.Source] = struct{}{}
	}
	slices.SortFunc(refs, func(a, b PartRef) int { return cmp.Compare(a.Span.Offset, b.Span.Offset) })
	for i := 1; i < len(refs); i++ {
		if refs[i-1].Span.End() > refs[i].Span.Offset {
			return nil, ErrCorrupt
		}
	}
	var runs []Run
	remainingInputs := 1 << 16
	pos := whole.Offset
	missing := func(end int64, reason string) error {
		if pos == end {
			return nil
		}
		if len(runs) >= limit {
			return ErrBudget
		}
		runs = append(runs, Run{Span: Span{Offset: pos, Length: end - pos}, State: Missing, Reason: reason})
		pos = end
		return nil
	}
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := missing(ref.Span.Offset, "no continuation reference"); err != nil {
			return nil, err
		}
		part, err := load(ctx, ref)
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if err == ErrGap {
			if err = missing(ref.Span.End(), "continuation record unavailable "+ref.Source); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if part.Owner != owner || part.Ref != ref {
			return nil, ErrCorrupt
		}
		if len(part.Runs) > limit-len(runs) {
			return nil, ErrBudget
		}
		for _, run := range part.Runs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if run.Offset != pos || !ref.Span.Contains(run.Span) || !ValidText(run.Reason, 2048) || !ValidText(run.Member, 1024) {
				return nil, ErrCorrupt
			}
			if run.Unit != nil {
				u := *run.Unit
				if run.State != Decoded || !ValidText(u.Codec, 32) || len(u.Inputs) == 0 || len(u.Inputs) > 256 {
					return nil, ErrCorrupt
				}
				if len(u.Inputs) > remainingInputs {
					return nil, ErrBudget
				}
				remainingInputs -= len(u.Inputs)
				u.Inputs = slices.Clone(u.Inputs)
				run.Unit = &u
			}
			switch run.State {
			case Data, Inferred:
				if run.Member == "" || !(Span{Offset: run.Physical, Length: run.Length}).Valid() {
					return nil, ErrCorrupt
				}
			case Missing, Unreadable, Zero:
				if run.Member != "" || run.Physical != 0 || run.Reason == "" {
					return nil, ErrCorrupt
				}
			case Decoded:
				if run.Unit == nil || run.Member != "" || run.Physical != 0 {
					return nil, ErrCorrupt
				}
			default:
				return nil, ErrCorrupt
			}
			runs = append(runs, run)
			pos = run.End()
		}
		if pos != ref.Span.End() {
			return nil, ErrCorrupt
		}
	}
	if err := missing(whole.End(), "no continuation reference"); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return runs, nil
}
