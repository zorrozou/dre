package export

import (
	"context"
	"reflect"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// The export pass must reproduce both the decoded bytes and the recorded
// input identities. Matching uncompressed sizes are not evidence of identity.
type checkedUnits struct {
	content.View
	proofs map[c.Span]*c.Decoding
}

func (v checkedUnits) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	return v.View.Read(ctx, w, func(p content.Piece) error {
		expected := v.proofs[p.Span]
		if expected != nil || p.State == c.Decoded || p.Decoding != nil {
			if expected == nil || !content.Decoded(p.Extent) || !reflect.DeepEqual(expected, p.Decoding) {
				return c.ErrIdentity
			}
		}
		return emit(p)
	})
}
func checkUnits(v content.View, x c.Candidate) (content.View, error) {
	var unitRuns map[c.Span]*c.Unit
	for _, r := range x.File.Runs {
		if r.Unit == nil {
			continue
		}
		if unitRuns == nil {
			unitRuns = make(map[c.Span]*c.Unit)
		}
		unitRuns[r.Span] = r.Unit
	}
	if len(unitRuns) == 0 {
		for _, e := range x.Content {
			if e.Decoding != nil || e.State == c.Decoded {
				return nil, c.ErrCorrupt
			}
		}
		return v, nil
	}
	checked := checkedUnits{View: v, proofs: make(map[c.Span]*c.Decoding)}
	for _, e := range x.Content {
		if e.Decoding == nil && e.State != c.Decoded {
			continue
		}
		u, ok := unitRuns[e.Span]
		d := e.Decoding
		if !ok || d == nil || d.Codec != u.Codec || d.OutputOffset != u.Skip || d.DecodedSize != u.DecodedSize {
			return nil, c.ErrCorrupt
		}
		delete(unitRuns, e.Span)
		if e.State == c.Missing && x.Disposition == "fragments" {
			continue
		}
		minimum := u.MinDecoded
		if minimum == 0 {
			minimum = u.DecodedSize
		}
		if !content.Decoded(e) || d.ActualSize < minimum {
			return nil, c.ErrCorrupt
		}
		checked.proofs[e.Span] = d
	}
	if len(unitRuns) != 0 {
		return nil, c.ErrCorrupt
	}
	return checked, nil
}
