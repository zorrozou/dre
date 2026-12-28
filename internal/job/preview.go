package job

import "math"

// ValidPreviewState protects the boundary between delivery and report-only
// checkpoints. Reopening a report cannot leave a pending publish operation.
func (st *State) ValidPreviewState() bool {
	if !st.validSampleState() {
		return false
	}
	q, r := st.Plan.Request, &st.Report
	s := &r.Summary
	if !q.ReportOnly {
		return !s.ReportOnly && s.Preview == nil
	}
	if !s.ReportOnly || q.ListOnly || q.Output != "" || st.Plan.OutputObject != "" || !q.CopyToLimit && q.Budget.WriteBytes != 0 ||
		st.Pending != nil || st.Staging != nil || st.Cleanup != "" || len(r.Receipts) != 0 || r.RawFragments != nil && len(r.RawFragments.Receipts) != 0 ||
		s.Delivered != 0 || s.Written != 0 || s.RawWritten != 0 || s.RawFiles != 0 || s.Hypotheses != 0 || s.AssumedZero != 0 {
		return false
	}
	p := s.Preview
	if st.Phase != "done" || r.Layout != nil && r.Layout.Selected == nil {
		return p == nil
	}
	if p == nil || p.Candidates < 0 || p.Candidates > len(r.Candidates) || p.Files < p.Candidates || p.Fragments < 0 || p.Fragments > p.Files ||
		p.Hypotheses < 0 || p.Hypotheses > p.Candidates || p.AssumedZero < 0 || p.RawWritten < 0 || p.Written < p.RawWritten || p.AssumedZero > p.Written-p.RawWritten {
		return false
	}
	if r.RawFragments == nil {
		return p.RawFiles == 0 && p.RawWritten == 0
	}
	a := r.RawFragments
	n := 3
	if a.PartialBytes != 0 {
		n++
	}
	var total int64
	for _, v := range []int64{a.DataBytes, a.IndexBytes, a.PartialBytes, a.MapBytes} {
		if v < 0 || v > math.MaxInt64-total {
			return false
		}
		total += v
	}
	return p.RawFiles == n && p.RawWritten == total
}
