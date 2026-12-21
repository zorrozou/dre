package fsdriver

import (
	"github.com/zorrozou/dre/internal/content"
	"slices"
)

// SliceRun crops one mapping to a nonempty absolute file interval. It
// preserves the original encoded stream and expansion charge. The caller
// must still validate membership, codec support and bounds via MapObject.
func SliceRun(r Run, keep Span) (Run, error) {
	if !r.Span.Contains(keep) {
		return Run{}, ErrRange
	}
	if !ValidText(r.Member, 1024) || !ValidText(r.Reason, 2048) || (r.State != Decoded && r.Unit != nil) {
		return Run{}, ErrCorrupt
	}
	delta := keep.Offset - r.Offset
	switch r.State {
	case Data, Inferred:
		if r.Member == "" || !(Span{Offset: r.Physical, Length: r.Length}).Valid() {
			return Run{}, ErrCorrupt
		}
		r.Physical += delta
	case Decoded:
		if r.Member != "" || r.Physical != 0 || r.Unit == nil {
			return Run{}, ErrCorrupt
		}
		u := *r.Unit
		if u.Codec == "" || !ValidText(u.Codec, 32) || len(u.Inputs) < 1 || len(u.Inputs) > 256 || u.DecodedSize < 1 || u.DecodedSize > MaxUnitBytes || u.Skip < 0 || u.Skip > u.DecodedSize-r.Length {
			return Run{}, ErrCorrupt
		}
		if (u.ZeroTail && u.MinDecoded == 0) || (u.MinDecoded != 0 && (u.MinDecoded < u.Skip+r.Length || u.MinDecoded > u.DecodedSize)) {
			return Run{}, ErrCorrupt
		}
		var total int64
		for _, in := range u.Inputs {
			if in.Member == "" || !ValidText(in.Member, 1024) || !(Span{Offset: in.Physical, Length: in.Length}).Valid() || in.Length > MaxUnitBytes-total {
				return Run{}, ErrCorrupt
			}
			total += in.Length
		}
		if !content.UnitAlignment(u, total) {
			return Run{}, ErrCorrupt
		}
		u.Inputs = slices.Clone(u.Inputs)
		u.Skip += delta
		r.Unit = &u
	case Zero, Missing, Unreadable:
		if r.Member != "" || r.Physical != 0 || r.Reason == "" {
			return Run{}, ErrCorrupt
		}
	default:
		return Run{}, ErrCorrupt
	}
	r.Span = keep
	return r, nil
}
