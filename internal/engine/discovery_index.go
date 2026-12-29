package engine

import (
	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// loadDiscovery can skip a marker search, never fingerprinting, format
// validation or the current job's digest, containment and delivery checks.
// Exact selection requires membership in the reviewed set. No path, content
// decision or byte range is inherited from a previous recovery.
func (x *run) loadDiscovery(q c.Request, drivers []driver.Driver) error {
	st := x.state
	s := &st.Report.Summary
	old, e := x.checkedIndex(true)
	if e != nil {
		return e
	}
	if st.Plan.IndexedSelection() {
		if e := catalog.CheckIndexedIDs(q, old.Report.Candidates); e != nil {
			return e
		}
	}
	m := old.Markers
	w := q.Read
	if a := s.CarveSelection; a != nil {
		w = a.Discovery
	}
	prior := old.Report.Summary
	if !q.Read.Contains(w) || old.Cursor != w.End() || old.Checked != m.Headers() || prior.Scanned != w.Length ||
		prior.Unscanned != 0 || len(m.Groups) != len(drivers) || prior.ReusedIndex != "" || len(old.Plan.Filesystems) != len(st.Plan.Filesystems) {
		return c.ErrCorrupt
	}
	if m.Count() > q.Budget.Candidates*4 {
		return limitMatches
	}
	if e = m.CheckRuns(drivers, q, w.End()); e != nil {
		return e
	}
	for _, g := range m.Groups {
		for _, a := range [][]int64{g.Headers, g.Footers} {
			// Job.Load also checks strict ordering within each group.
			if len(a) > 0 && (a[0] < w.Offset || a[len(a)-1] >= w.End()) {
				return c.ErrCorrupt
			}
		}
	}
	if !m.MatchGaps(x.losses, q.Read, w) {
		return c.ErrIdentity
	}
	if s.ReusedIndex != "" {
		// A resume must still match the producer and the exact marker set.
		if s.ReusedIndex != q.FromIndex || s.ReusedDiscoveryBytes != w.Length || s.ReusedMarkers != m.Count() ||
			st.Cursor != w.End() || !sameListing(st.Markers, m) {
			return c.ErrCorrupt
		}
		return x.ctx.Err()
	}
	if st.Phase != "scan" || st.Cursor != w.Offset || st.Checked != 0 || len(st.Markers.Groups) != 0 ||
		len(st.Markers.Gaps) != 0 || len(st.Report.Candidates) > 0 || len(st.Report.Receipts) > 0 ||
		s.ReusedMarkers != 0 || s.ReusedDiscoveryBytes != 0 {
		return c.ErrCorrupt
	}
	if e = x.ctx.Err(); e != nil {
		return e
	}
	if e = x.file.Check(); e != nil {
		return e
	}
	st.Markers = m
	st.ReusedMarkerDigest, e = st.ReuseDigest()
	if e != nil {
		return e
	}
	st.Cursor = w.End()
	s.Status = "scanning"
	s.ReusedIndex = q.FromIndex
	s.ReusedMarkers = m.Count()
	s.ReusedDiscoveryBytes = w.Length
	return x.save("index-loaded")
}

// A missing or mismatched producer is a resume admission failure.
// Keep the last durable checkpoint and its counters intact, just as
// when the input view no longer matches the approved plan.
func (x *run) recheckDiscovery() error {
	q := x.state.Plan.Request
	q.Read = x.view.Descriptor().Read
	drivers, filesystems, _, err := x.registry.ResolveWithRules(q.Drivers, q.Rules)
	if err != nil {
		return err
	}
	if q.FromIndex == "" || len(filesystems) != len(x.state.Plan.Filesystems) || len(drivers) == 0 {
		return c.ErrCorrupt
	}
	return x.loadDiscovery(q, drivers)
}
