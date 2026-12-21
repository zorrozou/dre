package content

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
)

// RenderAssumption is only for the private conditional-check and delivery
// paths. Logical file reads and traces return an explicit state without
// payload. A failed read, inferred physical address or missing member must
// never be treated as a proposed logical zero.
func RenderAssumption(p Piece) (Piece, error) {
	if p.State != c.AssumedZero {
		return p, nil
	}
	if p.SourceID != "" || p.Physical != 0 || p.Reason == "" || p.Derivation != nil || p.Mapping != nil || p.Decoding != nil ||
		len(p.Bytes) != 0 || !p.Span.Valid() || p.Length > 64<<10 {
		return Piece{}, c.ErrCorrupt
	}
	p.Bytes = make([]byte, p.Length)
	p.State = c.Zero
	return p, nil
}

// ZeroHypothesis presents a temporary rendering to a format checker or a
// writer. Never use the rendered view for provenance, coverage or discovery.
type ZeroHypothesis struct{ View }

func (v ZeroHypothesis) Read(ctx context.Context, w c.Span, emit func(Piece) error) error {
	if v.View == nil || emit == nil || Tracing(ctx) {
		return c.ErrRange
	}
	return v.View.Read(ctx, w, func(p Piece) error {
		q, e := RenderAssumption(p)
		if e != nil {
			return e
		}
		return emit(q)
	})
}
