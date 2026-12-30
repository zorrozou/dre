package job

import (
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
)

func (st *State) validReplayCatalog() bool {
	p := st.Plan
	survey := strings.Contains(p.Algorithm, c.ReplayCatalogVersion)
	if survey {
		q := p.Request
		if !q.ListOnly || q.ReplayAt != "" || q.SaveIndex || q.FromIndex != "" || len(p.Filesystems) != 1 ||
			len(st.Report.Filesystems) > 1 || len(st.Report.Candidates) != 0 || len(st.Report.Receipts) != 0 ||
			len(q.Methods) != 1 || !policy.BoundPlan(p, c.Grant{PlanID: p.ID}) {
			return false
		}
	}
	for _, r := range st.Report.Filesystems {
		if r.Replay == nil {
			if survey && r.Status == "completed" {
				return false
			}
			continue
		}
		if !survey || !r.Replay.Valid() || r.Driver != p.Filesystems[0] || !r.Probe.Matched ||
			r.Probe.Unsupported != "" || r.Status != "completed" && r.Status != "partial" ||
			r.Batches != 1 || r.Cursor != 0 || r.Objects != 0 || r.Filtered != 0 {
			return false
		}
	}
	return true
}
