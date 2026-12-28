package job

import (
	"slices"

	"github.com/zorrozou/dre/internal/driver"
)

func (st *State) validWindows() bool {
	q := st.Plan.Request
	f := q.CarveFilter
	a := st.Report.Summary.CarveSelection
	if f == nil || f.MaxStreamBlocks == 0 && f.MaxFooterSearchBlocks == 0 {
		return a == nil || len(a.Windows) == 0
	}
	if st.Report.Layout != nil && st.Report.Layout.Selected == nil {
		return a == nil
	}
	if a == nil || !f.ValidBlockLimits() || q.MaxRecord < 25 {
		return false
	}
	ds, systems, _, e := (driver.Registry{}).ResolveWithRules(q.Drivers, q.Rules)
	if e != nil || len(systems) > 0 {
		return false
	}
	w, e := driver.Windows(ds, q)
	if e != nil || !slices.Equal(w, a.Windows) {
		return false
	}
	limits := map[string]int64{}
	for _, entry := range w {
		limits[entry.Driver] = entry.Bytes
	}
	for _, x := range st.Report.Candidates {
		if limit, ok := limits[x.Driver]; ok && x.Region.Length > limit {
			return false
		}
	}
	return true
}
