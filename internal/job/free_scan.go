package job

import (
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
)

// The outer checksum is not sufficient to accept incompatible discovery
// scopes. Validate coordinates and accounting even for offline queries.
// The engine separately recomputes the allocation evidence on resume.
func (st *State) validFreeScan() bool {
	p, r := &st.Plan, &st.Report
	q, s := &p.Request, &r.Summary
	x := s.FreeScan
	mapped := q.ScanConfirmedFree && len(q.Methods) == 0
	if q.ScanConfirmedFree != strings.Contains(p.Algorithm, c.FreeScanVersion) || mapped != strings.Contains(p.Algorithm, c.MappedScanVersion) {
		return false
	}
	if !q.ScanConfirmedFree {
		return x == nil
	}
	if !policy.BoundPlan(*p, c.Grant{PlanID: p.ID}) || !q.FreeCarvesOnly || !p.HasCarvers() || len(p.Filesystems) != 1 || len(q.Methods) > 1 ||
		q.TrackBatches || q.Budget.ScanSeconds != 0 || q.ScanWorkers < 0 || q.ScanWorkers > c.MaxScanWorkers || q.SaveIndex || q.FromIndex != "" || q.RefreshIndex != "" || q.ScanWithHash || q.ScanShards != 0 || q.CarveFilter != nil ||
		s.CarveSelection != nil || s.IndexID != "" || s.ReusedIndex != "" {
		return false
	}
	w := q.Read
	if (q.Partition != 0) != (r.Layout != nil) {
		return false
	}
	if l := r.Layout; l != nil {
		z := l.Selected
		if z == nil {
			return x == nil && len(st.Markers.Groups) == 0 && len(r.Candidates) == 0 && len(r.Receipts) == 0
		}
		if z.Number != q.Partition || z.Available == nil || !w.Contains(*z.Available) {
			return false
		}
		w = *z.Available
	}
	if x == nil || !w.Valid() || x.Span != w || st.Cursor < w.Offset || st.Cursor > w.End() ||
		s.Scanned != st.Cursor-w.Offset || s.Unscanned != w.End()-st.Cursor ||
		!ValidID(x.EvidenceSHA256) || x.Observations < 1 || x.Observations > 1<<24 || int64(x.Observations) > w.Length ||
		x.Free < 0 || x.Free > w.Length || x.Unknown < 0 || x.Unknown > w.Length-x.Free || x.Occupied != w.Length-x.Free-x.Unknown ||
		x.Runs < 0 || x.Runs > (x.Observations+1)/2 || int64(x.Runs) > x.Free || (x.Runs == 0) != (x.Free == 0) ||
		x.Eligible < 0 || x.Eligible > x.Free || x.Eligible > s.Scanned || x.Free-x.Eligible > s.Unscanned ||
		x.Skipped != s.Scanned-x.Eligible || x.Skipped > w.Length-x.Free ||
		s.Status == "completed" && x.Unknown != 0 {
		return false
	}
	for i, g := range s.Gaps {
		if !w.Contains(g) || i > 0 && s.Gaps[i-1].End() >= g.Offset {
			return false
		}
	}
	left := s.ReadBytes
	for _, n := range []int64{x.InitialRead, x.MapRead, x.SearchRead} {
		if n < 0 || n > left {
			return false
		}
		left -= n
	}
	if st.Markers.Count() > q.Budget.Candidates*4 || st.Cursor == w.Offset && (x.SearchRead != 0 || len(st.Markers.Groups) != 0 || len(st.Markers.Gaps) != 0) {
		return false
	}
	if st.Cursor > w.Offset {
		if len(st.Markers.Groups) != len(q.Drivers)-1 {
			return false
		}
		for i, g := range st.Markers.Groups {
			if len(g.Runs) != 0 || g.Name != q.Drivers[i] || len(g.Headers) > 0 && g.Headers[0] < w.Offset || len(g.Footers) > 0 && g.Footers[0] < w.Offset {
				return false
			}
		}
	}
	switch st.Phase {
	case "scan":
		return st.Checked == 0 && len(r.Filesystems) == 0
	case "validate":
		return st.Cursor == w.End() && len(r.Filesystems) == 0
	case "filesystem", "streams", "export", "done":
		return st.Cursor == w.End() && st.Checked == st.Markers.Headers() && (st.Phase == "filesystem" || len(r.Filesystems) == 1)
	}
	return false
}
