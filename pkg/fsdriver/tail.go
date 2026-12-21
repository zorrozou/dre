package fsdriver

import (
	"context"
	"fmt"
	"slices"
)

// EstimateTail returns a separate, still unverified fragment. It can trim
// only a complete suffix of observed zeros after an observed nonzero byte.
// The original object remains intact. A credible EOF requires independent
// evidence. No all-zero or unreadable tail can prove an empty file.
func (v Volume) EstimateTail(ctx context.Context, original Object, limit int64) (Object, error) {
	if ctx == nil || limit < 1 || original.Fragment == nil {
		return Object{}, ErrRange
	}
	if limit > 16<<20 {
		return Object{}, ErrBudget
	}
	if e := ctx.Err(); e != nil {
		return Object{}, e
	}
	if e := ValidateFragment(original); e != nil {
		return Object{}, e
	}
	if len(original.Evidence) >= 256 {
		return Object{}, ErrBudget
	}
	view, e := v.MapObject("fragment-tail", original)
	if e != nil {
		return Object{}, e
	}
	o := original
	o.Runs = slices.Clone(original.Runs)
	o.Evidence = slices.Clone(original.Evidence)
	span := *original.Fragment
	o.Fragment = &span
	stop := max(int64(0), o.Size-limit)
	var estimate int64
	why := "no nonzero byte in the inspected suffix"
	for end := o.Size; end > stop && estimate == 0; {
		from := max(stop, end-4096)
		b, ok, e := Exact(ctx, view, from, end-from)
		if e != nil {
			return Object{}, e
		}
		if !ok {
			why = "gap in the inspected suffix"
			break
		}
		for j := len(b) - 1; j >= 0; j-- {
			if b[j] != 0 {
				estimate = from + int64(j) + 1
				break
			}
		}
		end = from
	}
	note := Finding{Check: "fragment length", Result: "unknown", Reason: why + ", retaining all ranges"}
	if estimate > 0 {
		note.Result = "estimated"
		note.Reason = fmt.Sprintf("last observed nonzero byte gives %d of %d bytes, trailing zeros may be original data, EOF unknown", estimate, original.Size)
		for i, r := range o.Runs {
			if r.End() >= estimate {
				o.Runs = o.Runs[:i+1]
				o.Runs[i].Length = estimate - r.Offset
				break
			}
		}
		o.Size = estimate
		o.Fragment.Length = estimate
	}
	o.Evidence = append(o.Evidence, note)
	if e := ValidateFragment(o); e != nil {
		return Object{}, e
	}
	return o, nil
}
