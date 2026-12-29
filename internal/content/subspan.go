package content

import c "github.com/zorrozou/dre/internal/contracts"

// Subspan borrows only the requested bytes and detaches the evidence.
// An address advances with the logical interval, but an encoded input
// describes the entire compression unit and a table record is an identity.
func (p Piece) Subspan(w c.Span) (Piece, error) {
	if !p.Span.Contains(w) {
		return Piece{}, c.ErrRange
	}
	var body []byte
	switch p.State {
	case c.Missing, c.Unreadable, c.AssumedZero:
		if len(p.Bytes) != 0 {
			return Piece{}, c.ErrCorrupt
		}
	case c.Data, c.Zero, c.Inferred, c.Rebuilt, c.Decoded:
		if int64(len(p.Bytes)) != p.Length {
			return Piece{}, c.ErrCorrupt
		}
		end := w.End() - p.Offset
		body = p.Bytes[w.Offset-p.Offset : end : end]
	default:
		return Piece{}, c.ErrCorrupt
	}
	x, _, err := ownedTrace(p.Extent)
	if err != nil {
		return Piece{}, err
	}
	advance := w.Offset - p.Offset
	shift := func(addr *int64) bool {
		if !(c.Span{Offset: *addr, Length: p.Length}).Valid() {
			return false
		}
		*addr += advance
		return true
	}
	// ownedTrace checked every mapping against the original length.
	if x.SourceID != "" && !shift(&x.Physical) {
		return Piece{}, c.ErrCorrupt
	}
	advanceMapping(x.Mapping, advance)
	if d := x.Derivation; d != nil {
		if d.Stripe != nil && !shift(&d.Stripe.Logical) {
			return Piece{}, c.ErrCorrupt
		}
		for i := range d.Inputs {
			input := &d.Inputs[i]
			if input.SourceID != "" && !shift(&input.Physical) {
				return Piece{}, c.ErrCorrupt
			}
			advanceMapping(input.Mapping, advance)
		}
	}
	if x.Decoding != nil && !shift(&x.Decoding.OutputOffset) {
		return Piece{}, c.ErrCorrupt
	}
	x.Span = w
	return Piece{Extent: x, Bytes: body}, nil
}
