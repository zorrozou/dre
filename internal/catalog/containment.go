package catalog

import (
	"math"
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Containment describes byte ranges, not semantic parentage. Every child
// points to one outermost witness. A crossing range is never covered. A
// failed or unavailable envelope cannot hide an intact inner member.
func Containment(r *c.Report, outerOnly bool) error {
	s := &r.Summary
	s.Outer, s.Nested, s.SuppressedNested, s.SuppressedBytes = 0, 0, 0, 0
	s.OuterStructured, s.NestedStructured = 0, 0
	var spans []*c.Candidate
	for i := range r.Candidates {
		item := &r.Candidates[i]
		item.ContainedBy = ""
		item.NestedReportOnly = false
		if item.CarvedWhole() {
			spans = append(spans, item)
		}
	}
	sort.Slice(spans, func(i, j int) bool {
		a, b := spans[i], spans[j]
		if a.ViewID != b.ViewID {
			return a.ViewID < b.ViewID
		}
		if a.Region.Offset != b.Region.Offset {
			return a.Region.Offset < b.Region.Offset
		}
		if a.Region.Length != b.Region.Length {
			return a.Region.Length > b.Region.Length
		}
		return a.ID < b.ID
	})
	var cover *c.Candidate
	for _, hit := range spans {
		outer, nested := &s.Outer, &s.Nested
		if hit.Grade == "structured" {
			outer, nested = &s.OuterStructured, &s.NestedStructured
		}
		if cover == nil || hit.ViewID != cover.ViewID || hit.Region.End() > cover.Region.End() {
			cover = hit
			(*outer)++
			continue
		}
		if cover.Region == hit.Region {
			(*outer)++
			continue
		}
		hit.ContainedBy = cover.ID
		(*nested)++
		if !outerOnly || cover.Disposition != "complete" || hit.Disposition != "complete" {
			continue
		}
		// If the same bytes will already be delivered by a filesystem peer, the
		// planned saving belongs to that correlation, never to both counters.
		if hit.Correlation != nil && hit.Correlation.DeliverVia != "" {
			continue
		}
		if hit.Region.Length > math.MaxInt64-s.SuppressedBytes {
			return c.ErrRange
		}
		hit.NestedReportOnly = true
		s.SuppressedNested++
		s.SuppressedBytes += hit.Region.Length
	}
	return nil
}
