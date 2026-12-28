package job

import (
	"sort"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Check both saved and in-progress receipts against allowed logical
// intervals. A receipt may never span a gap, even inside the output cap.
func (st *State) validPrefixRecords() bool {
	f := st.Plan.Request.CarveFilter
	if f == nil || f.MaxFileBlocks == 0 {
		for i := range st.Report.Candidates {
			if st.Report.Candidates[i].PrefixLimit != nil {
				return false
			}
		}
		return true
	}
	if !f.ValidBlockLimits() {
		return false
	}
	limits := map[string][]c.Span{}
	for i := range st.Report.Candidates {
		x := &st.Report.Candidates[i]
		if x.File != nil || !f.ValidPrefix(x) {
			return false
		}
		if _, ok := limits[x.ID]; ok {
			return false
		}
		if x.PrefixLimit == nil {
			limits[x.ID] = []c.Span{{Length: x.Region.Length}}
			continue
		}
		ranges, n, e := catalog.PrefixCoverage(x)
		if e != nil || n != x.PrefixLimit.Eligible {
			return false
		}
		if x.Disposition != "fragments" {
			ranges = nil
		}
		limits[x.ID] = ranges
	}
	valid := func(r c.Receipt) bool {
		a := limits[r.CandidateID]
		i := sort.Search(len(a), func(i int) bool { return a[i].End() > r.Logical.Offset })
		return i < len(a) && a[i].Contains(r.Logical)
	}
	for _, r := range st.Report.Receipts {
		if !valid(r) {
			return false
		}
	}
	return st.Pending == nil || valid(st.Pending.Receipt)
}
