package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/export"
	"github.com/zorrozou/dre/internal/job"
)

// Enforce the grant after validating every selected output (even a
// suppressed peer). Clipping a logical span can only shorten the same
// authorized source span. It must not reset a physical or logical offset.
func (x *run) limitCopy(parts []export.Part) ([]export.Part, error) {
	st := x.state
	q := st.Plan.Request
	r := &st.Report
	if !q.CopyToLimit {
		return parts, nil
	}
	if !st.ValidCopyState() {
		return nil, c.ErrCorrupt
	}
	plan, err := job.BuildCopyPlan(q, r.Candidates)
	if err != nil {
		return nil, err
	}
	if plan.Summary.EligibleFiles != len(parts) || len(plan.Units) > len(parts) {
		return nil, c.ErrCorrupt
	}
	parts = parts[:len(plan.Units)]
	for i, u := range plan.Units {
		a := &parts[i]
		n := a.Logical.Length
		if q.Budget.PayloadBytes > 0 {
			a.CheckPayload = true
			a.Payload = u.Payload
		}
		if a.ID != u.ID || a.Source.Length != n || a.Logical.Offset != u.Logical.Offset || a.AssumedZero != 0 || a.Expected != "" || a.LimitedFrom != 0 {
			return nil, c.ErrCorrupt
		}
		if u.CutFrom == 0 {
			if a.Logical != u.Logical || a.Name != u.Name {
				return nil, c.ErrCorrupt
			}
			continue
		}
		if i != len(parts)-1 || n != u.CutFrom || u.Logical.Length <= 0 || u.Logical.Length >= n {
			return nil, c.ErrCorrupt
		}
		a.Name = u.Name
		if err := a.LimitPrefix(u.Logical.Length); err != nil {
			return nil, err
		}
	}
	if r.Summary.CopyLimit == nil {
		r.Summary.CopyLimit = &plan.Summary
		if err := x.save("copy-planned"); err != nil {
			return nil, err
		}
	}
	return parts, nil
}
