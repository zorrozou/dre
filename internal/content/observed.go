package content

import c "github.com/zorrozou/dre/internal/contracts"

// Observed reports whether a logical piece can contribute to a verified
// checksum. Even if a driver supplied plausible placeholder bytes, inferred
// ranges must interrupt continuity. Proven logical zeros are different.
func Observed(p Piece) (bool, error) {
	if !p.Span.Valid() {
		return false, c.ErrCorrupt
	}
	switch p.State {
	case c.Missing, c.Unreadable, c.AssumedZero:
		if len(p.Bytes) != 0 {
			return false, c.ErrCorrupt
		}
		return false, nil
	case c.Inferred:
		return false, nil
	case c.Data, c.Zero, c.Rebuilt, c.Decoded:
		if int64(len(p.Bytes)) != p.Length || p.State == c.Rebuilt && !Reconstructed(p.Extent) || p.State == c.Decoded && !Decoded(p.Extent) {
			return false, c.ErrCorrupt
		}
		if p.State == c.Zero {
			for _, b := range p.Bytes {
				if b != 0 {
					return false, c.ErrCorrupt
				}
			}
		}
		return true, nil
	default:
		return false, c.ErrCorrupt
	}
}
