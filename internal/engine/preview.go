package engine

import (
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/export"
)

// preview receives the same vetted output units as the publisher, after
// deduplication and containment. Nothing here opens or stages a destination.
func (x *run) preview(parts []export.Part, ordinary, direct int) error {
	st := x.state
	if !st.Plan.Request.ReportOnly || !st.ValidPreviewState() || ordinary < 0 || ordinary > direct || direct > len(parts) {
		return c.ErrCorrupt
	}
	p := c.Preview{Files: ordinary, RawFiles: direct - ordinary, TrimFiles: len(parts) - direct}
	decisions := make(map[string]string, len(st.Report.Candidates))
	for i := range st.Report.Candidates {
		a := &st.Report.Candidates[i]
		if _, exists := decisions[a.ID]; exists {
			return c.ErrCorrupt
		}
		decisions[a.ID] = a.Disposition
	}
	for i, part := range parts {
		if err := x.ctx.Err(); err != nil {
			return err
		}
		n := part.Logical.Length
		if n < 0 || n > math.MaxInt64-p.Written || part.AssumedZero < 0 || part.AssumedZero > n {
			return c.ErrRange
		}
		p.Written += n
		if i >= direct {
			p.TrimWritten += n
			continue
		}
		if i >= ordinary {
			p.RawWritten += n
			continue
		}
		if i == 0 || part.ID != parts[i-1].ID {
			p.Candidates++
		}
		if part.LimitedFrom != 0 {
			p.Fragments++
			continue
		}
		switch decisions[part.ID] {
		case "fragments":
			p.Fragments++
		case "hypothesis":
			p.Hypotheses++
			p.AssumedZero += part.AssumedZero
		case "mapped", "complete":
		default:
			return c.ErrCorrupt
		}
	}
	s := &st.Report.Summary
	if st.Phase == "done" && (s.Preview == nil || *s.Preview != p) {
		return c.ErrCorrupt
	}
	s.Preview = &p
	if x.inspect != nil {
		return x.inspect.read(x, parts[:ordinary])
	}
	return nil
}
