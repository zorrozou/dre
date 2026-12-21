package fsdriver

// SliceEncoded selects one complete independent stream from a sequence
// of stored regions. keep is relative to the start of the concatenation.
// The caller validates the frame, lengths and checksums before slicing.
// For logical reads within a stream, pass the full stream to SliceRun.
// MapObject or PageReader still checks the underlying volume.
func SliceEncoded(inputs []EncodedRange, keep Span) ([]EncodedRange, error) {
	if !keep.Valid() || len(inputs) == 0 || len(inputs) > 256 {
		return nil, ErrRange
	}
	var pos int64
	var out []EncodedRange
	for _, part := range inputs {
		if part.Member == "" || !ValidText(part.Member, 1024) || !(Span{Offset: part.Physical, Length: part.Length}).Valid() || part.Length > MaxUnitBytes-pos {
			return nil, ErrCorrupt
		}
		end := pos + part.Length
		a, b := max(pos, keep.Offset), min(end, keep.End())
		if a < b {
			part.Physical += a - pos
			part.Length = b - a
			out = append(out, part)
		}
		pos = end
	}
	if keep.End() > pos {
		return nil, ErrRange
	}
	return out, nil
}
