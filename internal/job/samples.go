package job

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"strings"
)

// A normal report-only plan never gains a byte allowance implicitly.
// Counted releases can occur only after the estimation has completed.
func (st *State) validSampleState() bool {
	q := st.Plan.Request
	use := st.Report.Summary.PreviewUsage
	marked := strings.Contains(st.Plan.Algorithm, c.SampleVersion)
	if q.PreviewBudget == 0 {
		return use == nil && !marked
	}
	if !q.ReportOnly || q.PreviewBudget < 1 || q.PreviewBudget > c.MaxPreviewBudget || !marked || use == nil || use.Limit != q.PreviewBudget {
		return false
	}
	if use.Used == 0 {
		return use.Calls == 0
	}
	return st.Phase == "done" && st.Report.Summary.Preview != nil && use.Used > 0 && use.Used <= use.Limit && use.Calls > 0 && use.Calls <= use.Used && use.Used <= use.Calls*c.MaxSampleBytes
}
