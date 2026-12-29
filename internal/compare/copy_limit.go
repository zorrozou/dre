package compare

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

// The candidate grade describes discovery. Delivery statistics must
// reflect the authorized copy prefix and count a clipped file as partial.
func applyCopyLimit(r c.Report, q c.Request, entries map[string]*entry, pending bool) error {
	s := r.Summary
	if !q.CopyToLimit {
		if s.CopyLimit != nil {
			return c.ErrCorrupt
		}
		for _, rec := range r.Receipts {
			if rec.LimitedFrom != 0 {
				return c.ErrCorrupt
			}
		}
		return nil
	}
	if s.CopyLimit == nil {
		if (pending || r.Layout != nil && r.Layout.Selected == nil) && len(r.Receipts) == 0 {
			return nil
		}
		return c.ErrCorrupt
	}
	p, e := job.BuildCopyPlan(q, r.Candidates)
	if e != nil || p.Summary != *s.CopyLimit || len(r.Receipts) > len(p.Units) || !pending && !q.ReportOnly && len(r.Receipts) != len(p.Units) {
		return c.ErrCorrupt
	}

	for i, rec := range r.Receipts {
		if !p.Units[i].Matches(rec, true) {
			return c.ErrCorrupt
		}
	}
	for _, u := range p.Units {
		item := entries[u.ID]
		if item == nil {
			return c.ErrCorrupt
		}
		item.planned += u.Logical.Length
		item.plannedFiles++
	}
	for _, item := range entries {
		x := item.x
		if x.SelectionExcluded || x.Disposition == "withheld" || x.NestedReportOnly || x.Correlation != nil && x.Correlation.DeliverVia != "" && x.Correlation.DeliverVia != x.ID {
			continue
		}
		expected := x.Readable
		if x.PrefixLimit != nil {
			expected = x.PrefixLimit.Eligible
		}
		if item.plannedFiles == 0 || item.planned < expected {
			item.delivery.CopyLimited = true
		}
	}
	return nil
}
