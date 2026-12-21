package fsdriver

// FragmentObject builds a historical candidate from file-relative data
// ranges when the original length cannot be established. Runs are sorted
// by the caller. Gaps between them remain unknown, never implicit zeros.
// The result is eligible only for explicitly authorized part delivery.
func FragmentObject(key Key, runs []Run, reason string) (Object, error) {
	if len(runs) == 0 || len(runs) > 32768 || reason == "" || !ValidText(reason, 2048) || key.Volume == "" || key.Object == "" {
		return Object{}, ErrRange
	}
	first := runs[0].Offset
	end := first
	o := Object{Key: key, Status: Historical, Evidence: []Finding{{Check: "fragment", Result: "unbound", Reason: reason}}}
	for _, r := range runs {
		if !r.Valid() || r.Offset < end {
			return Object{}, ErrRange
		}
		if r.Offset > end {
			o.Runs = append(o.Runs, Run{Span: Span{Offset: end - first, Length: r.Offset - end}, State: Missing, Reason: "no evidence between retained ranges"})
		}
		end = r.End()
		r.Offset -= first
		o.Runs = append(o.Runs, r)
		if len(o.Runs) > 32768 {
			return Object{}, ErrBudget
		}
	}
	o.Size = end - first
	o.Fragment = &Span{Offset: first, Length: o.Size}
	if e := ValidateFragment(o); e != nil {
		return Object{}, e
	}
	return o, nil
}

// ValidateFragment rechecks a fragment even when constructed by a driver
// without FragmentObject. Such an object has neither a proven path nor
// ownership of the logical gaps around surviving extents.
func ValidateFragment(o Object) error {
	if o.Fragment == nil {
		return nil
	}
	if !o.Fragment.Valid() || o.Fragment.Length != o.Size || o.Status != Historical || len(o.Links) != 0 || len(o.Runs) == 0 || len(o.Runs) > 32768 {
		return ErrCorrupt
	}
	end := int64(0)
	for _, r := range o.Runs {
		if !r.Valid() || r.Offset != end || r.Unit != nil || !ValidText(r.Reason, 2048) {
			return ErrCorrupt
		}
		switch r.State {
		case Data:
			if r.Member == "" || !ValidText(r.Member, 256) || !(Span{Offset: r.Physical, Length: r.Length}).Valid() {
				return ErrCorrupt
			}
		case Missing:
			if r.Member != "" || r.Physical != 0 || r.Reason == "" {
				return ErrCorrupt
			}
		default:
			return ErrCorrupt
		}
		end = r.End()
	}
	if end != o.Size {
		return ErrCorrupt
	}
	return nil
}
