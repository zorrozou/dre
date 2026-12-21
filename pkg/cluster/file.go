package cluster

import f "github.com/zorrozou/dre/pkg/fsdriver"

// Segment is a sequence of Count clusters in file order. First identifies
// a physical cluster for Data or Inferred. Missing or Zero has no address.
// Never use Zero for a missing chain or for an unallocated deleted file.
type Segment struct {
	First, Count uint64
	State        f.State
	Reason       string
}

// Map describes a stream with a proven initialized length. Unknown bytes
// through initialized are missing. Only the format-defined tail is zero.
// Pass initialized=size on filesystems without a distinct valid length.
func (g Grid) Map(member string, size, initialized int64, segments []Segment) ([]f.Run, error) {
	if g.Count() == 0 || member == "" || size < 0 || initialized < 0 || initialized > size || len(segments) > 1<<20 {
		return nil, f.ErrRange
	}
	var runs []f.Run
	add := func(r f.Run) error {
		if n := len(runs); n > 0 {
			prev := &runs[n-1]
			physical := r.State == f.Data || r.State == f.Inferred
			if prev.End() == r.Offset && prev.State == r.State && prev.Reason == r.Reason && (!physical || prev.Physical+prev.Length == r.Physical) {
				prev.Length += r.Length
				return nil
			}
		}
		if len(runs) >= 32768 {
			return f.ErrBudget
		}
		runs = append(runs, r)
		return nil
	}
	pos := int64(0)
	for _, seg := range segments {
		if seg.Count == 0 || pos >= size || seg.Count > uint64((size-1-pos)/g.Unit)+1 || !f.ValidText(seg.Reason, 2048) {
			return nil, f.ErrRange
		}
		r := f.Run{State: seg.State, Reason: seg.Reason}
		switch seg.State {
		case f.Data, f.Inferred:
			span, e := g.Range(seg.First, seg.Count)
			if e != nil {
				return nil, e
			}
			if seg.State == f.Inferred && seg.Reason == "" {
				return nil, f.ErrCorrupt
			}
			r.Member = member
			r.Physical = span.Offset
		case f.Missing, f.Zero, f.Unreadable:
			if seg.First != 0 || seg.Reason == "" {
				return nil, f.ErrCorrupt
			}
		default:
			return nil, f.ErrCorrupt
		}
		end := size
		if seg.Count <= uint64((size-pos)/g.Unit) {
			end = pos + int64(seg.Count)*g.Unit
		}
		if pos < initialized {
			r.Span = f.Span{Offset: pos, Length: min(end, initialized) - pos}
			if err := add(r); err != nil {
				return nil, err
			}
		}
		pos = end
	}
	if pos < initialized {
		if err := add(f.Run{Span: f.Span{Offset: pos, Length: initialized - pos}, State: f.Missing, Reason: "allocation chain incomplete"}); err != nil {
			return nil, err
		}
	}
	if initialized < size {
		if err := add(f.Run{Span: f.Span{Offset: initialized, Length: size - initialized}, State: f.Zero, Reason: "beyond initialized data"}); err != nil {
			return nil, err
		}
	}
	return runs, nil
}
