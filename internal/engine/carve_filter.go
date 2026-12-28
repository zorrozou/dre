package engine

import (
	"slices"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// bindCarveSelection uses the resolved partition/view, never the size of
// the containing image in place of a smaller partition. Source fingerprinting
// still covers the original grant, so old checkpoints cannot be spliced.
func (x *run) bindCarveSelection(resume bool) error {
	st := x.state
	q := st.Plan.Request
	s := &st.Report.Summary
	if q.CarveFilter == nil || layoutReportOnly(st) {
		if s.CarveSelection != nil {
			return c.ErrCorrupt
		}
		return nil
	}
	w := x.view.Descriptor().Read
	starts, e := q.CarveFilter.Starts(w)
	if e != nil {
		return e
	}
	formats, systems, _, e := x.registry.ResolveWithRules(q.Drivers, q.Rules)
	if e != nil || len(systems) > 0 || len(formats) == 0 || q.RawBlockSize != 0 {
		return c.ErrGrant
	}
	windows, e := driver.Windows(formats, q)
	if e != nil {
		return e
	}
	scan := discovery(starts, w, formats)
	if !resume {
		s.CarveSelection = &c.CarveSelection{Starts: starts, Discovery: scan, Windows: windows}
		st.Cursor = scan.Offset
		return nil
	}
	a := s.CarveSelection
	if a == nil || !slices.Equal(a.Windows, windows) || a.Starts != starts || a.Discovery != scan || st.Cursor < scan.Offset || st.Cursor > scan.End() ||
		st.Phase != "scan" && st.Cursor != scan.End() || !a.ValidExclusions(*q.CarveFilter) || a.Remaining(q.Budget.Candidates-len(st.Report.Candidates)) < 0 {
		return c.ErrCorrupt
	}
	for i := range st.Report.Candidates {
		hit := &st.Report.Candidates[i]
		if hit.File != nil || !q.CarveFilter.Allows(w, hit.Region) || !catalog.Eligible(q.CarveFilter, hit) {
			return c.ErrCorrupt
		}
	}
	return nil
}

// A simple literal marker can be bounded cheaply. ZIP can point backwards
// from a directory. Other prepared, footer, grid or next-marker searches
// must retain context so that a window cannot promote a tentative endpoint.
func discovery(starts, w c.Span, ds []driver.Driver) c.Span {
	var delta int64
	for _, d := range ds {
		if d.Name == "zip" || d.Blocks != nil || d.Prepare != nil || d.Footer != "" || d.PreviousHeaders || d.UntilNext {
			return w
		}
		delta = max(delta, d.Offset)
	}
	starts.Length += min(delta, w.End()-starts.End())
	return starts
}
