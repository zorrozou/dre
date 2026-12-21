package usage

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// RestrictDeleted checks only already-readable runs of this member. Missing,
// inferred and sparse spans, as well as data on other members, stay unchanged.
// The returned count is the number of newly withheld bytes.
func (ix *Index) RestrictDeleted(ctx context.Context, m f.Member, after Stamp, owner string, runs []f.Run) ([]f.Run, int64, error) {
	if ix == nil || m.ID == "" || m.View == nil {
		return nil, 0, f.ErrRange
	}
	var out []f.Run
	var blocked, cursor int64
	appendRun := func(r f.Run) error {
		if r.Offset != cursor || !r.Span.Valid() {
			return f.ErrCorrupt
		}
		cursor = r.End()
		if len(out) > 0 {
			prev := &out[len(out)-1]
			if prev.State == r.State && prev.Member == r.Member && prev.Reason == r.Reason && (r.State == f.Missing || r.State == f.Data && prev.Physical+prev.Length == r.Physical) {
				prev.Length += r.Length
				return nil
			}
		}
		if len(out) >= 32768 {
			return f.ErrBudget
		}
		out = append(out, r)
		return nil
	}
	for _, r := range runs {
		if e := ctx.Err(); e != nil {
			return nil, 0, e
		}
		if !r.Span.Valid() || r.Offset != cursor {
			return nil, 0, f.ErrCorrupt
		}
		if r.State != f.Data || r.Member != m.ID {
			if e := appendRun(r); e != nil {
				return nil, 0, e
			}
			continue
		}
		pieces, e := ix.Assess(ctx, m.View.Descriptor(), f.Span{Offset: r.Physical, Length: r.Length}, after, owner)
		if e != nil {
			return nil, 0, e
		}
		for _, piece := range pieces {
			next := r
			next.Physical = piece.Offset
			next.Offset = r.Offset + (piece.Offset - r.Physical)
			next.Length = piece.Length
			if piece.ExcludeDeleted() {
				next.Member = ""
				next.State = f.Missing
				next.Physical = 0
				next.Reason = piece.Reason()
				for _, ref := range piece.References {
					rec, _ := ix.Evidence(ref)
					if !rec.Confirmed {
						continue
					}
					match := rec.At.Timeline == after.Timeline && rec.At.Order > after.Order && after.Timeline != ""
					if rec.Kind == Used || rec.Kind == Shared || rec.Kind == Reserved || match && (rec.Kind == Written || rec.Kind == Claimed && (rec.Owner == "" || rec.Owner != owner)) {
						next.Reason += " (" + rec.Source + ")"
						break
					}
				}
				blocked += piece.Length
			}
			if e = appendRun(next); e != nil {
				return nil, 0, e
			}
		}
	}
	return out, blocked, nil
}
