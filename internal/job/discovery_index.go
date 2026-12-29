package job

import (
	"encoding/json"
	"strings"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
)

// ScopedIndexID binds the sealed inventory and approved source bytes
// to the input and workspace graph, retaining the producer job prefix.
func ScopedIndexID(base, scope string) string {
	id, _, _ := strings.Cut(base, ".")
	return id + "." + checksum([]byte("dre/block-index/2\x00"+base+"\x00"+scope))
}

// DiscoverySeal keeps filesystem indexes unchanged. A carver must also
// bind its input markers: a published candidate list can omit signatures
// whose validation failed or whose outputs were excluded by a filter.
func (st *State) DiscoverySeal() (string, error) {
	inventory := st.Report
	inventory.Summary = c.Summary{}
	b, e := json.Marshal(struct {
		Version     string
		Plan        c.PlanSpec
		Fingerprint string
		Inventory   c.Report
		Discovery   carve.Markers
	}{"dre/carve-index/1", st.Plan, st.Digest, inventory, st.Markers})
	if e != nil {
		return "", e
	}
	return st.Plan.ID + "." + checksum(b), nil
}

// ReuseDigest binds this saved checkpoint to the copied discovery pass.
// During resume, the original index and an independent source observation
// must also match. This alone is not proof of the origin of the data.
func (st *State) ReuseDigest() (string, error) {
	b, e := json.Marshal(struct {
		Job, Source, Index string
		Discovery          carve.Markers
	}{st.Plan.ID, st.Digest, st.Plan.Request.FromIndex, st.Markers})
	if e != nil {
		return "", e
	}
	return checksum(b), nil
}

// validDiscovery validates offline coverage and marker accounting. It
// cannot vouch for the present source bytes or an untrusted workspace.
func (st *State) validDiscovery() bool {
	p, r := &st.Plan, &st.Report
	q, s := &p.Request, &r.Summary
	if st.DiscoveryScope != "" && (len(p.Filesystems) != 0 || !q.SaveIndex || p.Placement == "" || st.Phase != "done" || s.IndexID == "") {
		return false
	}
	counts := s.ReusedDiscoveryBytes != 0 || s.ReusedMarkers != 0 || st.ReusedMarkerDigest != ""
	if len(p.Filesystems) != 0 || !q.SaveIndex && q.FromIndex == "" {
		return !counts
	}
	if q.ListOnly || q.Selecting() || len(q.Drivers) == 0 || q.SaveIndex == (q.FromIndex != "") ||
		len(r.Filesystems) > 0 || !strings.Contains(p.Algorithm, "+carveindex/1") || !policy.BoundPlan(*p, c.Grant{PlanID: p.ID}) {
		return false
	}
	w := q.Read
	if r.Layout != nil {
		if r.Layout.Selected == nil {
			return !counts && s.ReusedIndex == "" && s.IndexID == "" && len(st.Markers.Groups) == 0 && len(r.Candidates) == 0 && len(r.Receipts) == 0
		}
		if r.Layout.Selected.Available == nil || !w.Contains(*r.Layout.Selected.Available) {
			return false
		}
		w = *r.Layout.Selected.Available
	}
	full := w
	if (s.CarveSelection == nil) != (q.CarveFilter == nil) {
		return false
	}
	if a := s.CarveSelection; a != nil {
		starts, e := q.CarveFilter.Starts(w)
		if e != nil || starts != a.Starts || !w.Contains(a.Discovery) || !a.Discovery.Contains(starts) {
			return false
		}
		w = a.Discovery
	}
	if !w.Valid() || st.Cursor < w.Offset || st.Cursor > w.End() || s.Scanned != st.Cursor-w.Offset ||
		s.Unscanned != w.End()-st.Cursor || st.Markers.Count() > q.Budget.Candidates*4 {
		return false
	}
	if st.Cursor == w.Offset {
		return st.Phase == "scan" && st.Checked == 0 && len(st.Markers.Groups) == 0 && len(st.Markers.Gaps) == 0 &&
			!counts && s.ReusedIndex == "" && s.IndexID == "" && len(r.Candidates) == 0 && len(r.Receipts) == 0
	}
	if len(st.Markers.Groups) != len(q.Drivers) {
		return false
	}
	for i, g := range st.Markers.Groups {
		if g.Name != q.Drivers[i] || len(g.Headers) > 0 && g.Headers[0] < w.Offset || len(g.Footers) > 0 && g.Footers[0] < w.Offset {
			return false
		}
	}
	covered := c.Span{Offset: w.Offset, Length: st.Cursor - w.Offset}
	if !st.Markers.MatchGaps(s.Gaps, full, covered) {
		return false
	}
	switch st.Phase {
	case "scan":
		if st.Checked != 0 {
			return false
		}
	case "validate":
		if st.Cursor != w.End() {
			return false
		}
	case "filesystem", "streams", "export", "done":
		if st.Cursor != w.End() || st.Checked != st.Markers.Headers() {
			return false
		}
	default:
		return false
	}
	if q.FromIndex != "" {
		want, e := st.ReuseDigest()
		return e == nil && st.ReusedMarkerDigest == want && s.ReusedIndex == q.FromIndex && s.IndexID == "" && s.ReusedDiscoveryBytes == w.Length &&
			s.ReusedMarkers == st.Markers.Count() && st.Cursor == w.End()
	}
	if counts || s.ReusedIndex != "" {
		return false
	}
	if st.Phase != "done" {
		return s.IndexID == ""
	}
	id, seal, ok := strings.Cut(s.IndexID, ".")
	if !ok || id != p.ID || !ValidID(seal) {
		return false
	}
	// A saved scope allows offline seal verification. It never proves
	// the present device identity. Execution must recheck that separately.
	want, e := st.DiscoverySeal()
	if e != nil {
		return false
	}
	if p.Placement != "" {
		if !ValidID(st.DiscoveryScope) {
			return false
		}
		want = ScopedIndexID(want, st.DiscoveryScope)
	}
	return s.IndexID == want
}
