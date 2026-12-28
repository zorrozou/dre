package job

import "github.com/zorrozou/dre/internal/catalog"

// A reference threshold cannot grant delivery. Check it against the
// committed rule class, its driver and the separate evidence grade.
func (st *State) validCarveThresholds() bool {
	q := st.Plan.Request
	f := q.CarveFilter
	a := st.Report.Summary.CarveSelection
	if f != nil && !f.ValidThresholds() {
		return false
	}
	if a != nil {
		if f == nil || !a.ValidExclusions(*f) || a.Remaining(q.Budget.Candidates-len(st.Report.Candidates)) < 0 {
			return false
		}
	} else if f != nil && (st.Report.Layout == nil || st.Report.Layout.Selected != nil) {
		return false
	}
	for i := range st.Report.Candidates {
		x := &st.Report.Candidates[i]
		if !catalog.Eligible(f, x) {
			return false
		}
	}
	return true
}
