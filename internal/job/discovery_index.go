package job

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/catalog"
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
		Version      string
		Plan         c.PlanSpec
		Fingerprint  string
		Inventory    c.Report
		Discovery    carve.Markers
		RegionHashes []byte `json:"region_hashes,omitempty"`
		RefreshMask  []byte `json:"refresh_mask,omitempty"`
	}{"dre/carve-index/1", st.Plan, st.Digest, inventory, st.Markers, st.RegionHashes, st.RefreshMask})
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

// BindRegions stores the bounded table once, on completion. Reopened
// jobs must reproduce every entry from their current fingerprint pass.
func (st *State) BindRegions(sums, mask []byte) error {
	s := &st.Report.Summary
	width, n := carve.RegionLayout(st.Plan.Request.Read)
	if st.Phase != "done" || !st.Plan.Request.TrackBatches || n == 0 || len(sums) != n*sha256.Size {
		return c.ErrCorrupt
	}
	if s.IndexID != "" && !bytes.Equal(sums, st.RegionHashes) {
		return c.ErrIdentity
	}
	if key := st.Plan.Request.RefreshIndex; key != "" {
		info, e := carve.RefreshStats(st.Plan.Request.Read, key, mask)
		if e != nil || s.IndexID != "" && !bytes.Equal(mask, st.RefreshMask) {
			return c.ErrIdentity
		}
		s.IndexRefresh = &info
		st.RefreshMask = mask
	} else if len(mask) > 0 {
		return c.ErrCorrupt
	}
	st.RegionHashes = sums
	s.IndexRegions = n
	s.IndexRegionBytes = width
	return nil
}

func (st *State) validRefresh() bool {
	p, s := &st.Plan, &st.Report.Summary
	q := &p.Request
	enabled := q.RefreshIndex != ""
	stream := enabled && q.ScanWithHash
	if enabled != strings.Contains(p.Algorithm, c.RefreshVersion) || stream != strings.Contains(p.Algorithm, c.StreamRefreshVersion) ||
		stream && (q.Read.Length > c.MaxStreamRegion*c.MaxIndexedRegions || q.ScanShards != 0 || len(q.MemberSHA256) != 0) {
		return false
	}
	if enabled {
		id, key, ok := strings.Cut(q.RefreshIndex, ".")
		if !ok || !ValidID(id) || !ValidID(key) || id == p.ID || !q.TrackBatches || p.Placement != "" {
			return false
		}
	}
	if !enabled || st.Phase != "done" {
		return len(st.RefreshMask) == 0 && s.IndexRefresh == nil
	}
	info, e := carve.RefreshStats(q.Read, q.RefreshIndex, st.RefreshMask)
	return e == nil && s.IndexRefresh != nil && info == *s.IndexRefresh
}

func (st *State) validRegions() bool {
	p, s := &st.Plan, &st.Report.Summary
	q := &p.Request
	empty := len(st.RegionHashes) == 0 && s.IndexRegions == 0 && s.IndexRegionBytes == 0
	if q.TrackBatches != strings.Contains(p.Algorithm, c.BatchIndexVersion) {
		return false
	}
	if !q.TrackBatches {
		return empty && p.BatchRules == ""
	}
	if !q.SaveIndex || q.FromIndex != "" || len(p.Filesystems) != 0 || !p.HasCarvers() || !ValidID(p.BatchRules) || q.CarveFilter != nil || q.Partition != 0 || q.Budget.ScanSeconds != 0 {
		return false
	}
	if st.Phase != "done" {
		return empty
	}
	size, n := carve.RegionLayout(q.Read)
	return n > 0 && len(st.RegionHashes) == n*sha256.Size && s.IndexRegions == n && s.IndexRegionBytes == size
}

// validDiscovery validates offline coverage and marker accounting. It
// cannot vouch for the present source bytes or an untrusted workspace.
func (st *State) validDiscovery() bool {
	p, r := &st.Plan, &st.Report
	q, s := &p.Request, &r.Summary
	if !st.validRegions() || !st.validRefresh() {
		return false
	}
	if st.DiscoveryScope != "" && (!p.HasCarvers() || !q.SaveIndex || p.Placement == "" || st.Phase != "done" || s.IndexID == "") {
		return false
	}
	counts := s.ReusedDiscoveryBytes != 0 || s.ReusedMarkers != 0 || st.ReusedMarkerDigest != ""
	indexed := q.SaveIndex || q.FromIndex != ""
	mixed := indexed && len(p.Filesystems) != 0 && p.HasCarvers()
	// Detect a missing marker prefix even if the request now resembles
	// a filesystem-only job. Do not fall through to its weaker shape check.
	if strings.Contains(p.Algorithm, c.MixedIndexVersion) != mixed || !st.validIndexedSelection() {
		return false
	}
	if !indexed || len(p.Filesystems) > 0 && !mixed {
		return !counts
	}
	// Filesystem specs occupy the suffix of the ordered driver list.
	count := len(q.Drivers) - len(p.Filesystems)
	version := "+carveindex/1"
	if mixed {
		version = c.MixedIndexVersion
	}
	if q.ListOnly || q.Selecting() && !p.IndexedSelection() || count <= 0 || q.SaveIndex == (q.FromIndex != "") ||
		len(r.Filesystems) > len(p.Filesystems) || !strings.Contains(p.Algorithm, version) || !policy.BoundPlan(*p, c.Grant{PlanID: p.ID}) {
		return false
	}
	for i, spec := range p.Filesystems {
		if q.Drivers[count+i] != spec.Name || i < len(r.Filesystems) && r.Filesystems[i].Driver != spec {
			return false
		}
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
		return st.Phase == "scan" && st.Checked == 0 && len(r.Filesystems) == 0 && len(st.Markers.Groups) == 0 && len(st.Markers.Gaps) == 0 &&
			!counts && s.ReusedIndex == "" && s.IndexID == "" && len(r.Candidates) == 0 && len(r.Receipts) == 0
	}
	if len(st.Markers.Groups) != count {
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
		if len(r.Filesystems) != 0 || st.Checked != 0 {
			return false
		}
	case "validate":
		if len(r.Filesystems) != 0 || st.Cursor != w.End() {
			return false
		}
	case "filesystem", "streams", "export", "done":
		if st.Phase != "filesystem" && len(r.Filesystems) != len(p.Filesystems) {
			return false
		}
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

// Incomplete validation checkpoints still carry the full, unfiltered
// candidate prefix. They cannot already contain a delivery.
func (st *State) validIndexedSelection() bool {
	p, r := &st.Plan, &st.Report
	q := &p.Request
	enabled := p.IndexedSelection()
	if strings.Contains(p.Algorithm, c.IndexedSelectionVersion) != enabled {
		return false
	}
	if !enabled {
		return !r.HasExclusions()
	}
	switch st.Phase {
	case "streams", "export", "done":
	default:
		return !r.HasExclusions() && len(r.Receipts) == 0 && len(r.Trimmed) == 0 && st.Pending == nil && st.Batch == nil && st.Staging == nil
	}
	if !slices.IsSorted(q.CandidateIDs) || catalog.IndexedDelivery(*p, r, true) != nil {
		return false
	}
	// In-flight receipts, including trims and renamed files, must
	// be tied to the same approved set before offline queries too.
	selected := func(id string) bool { _, ok := slices.BinarySearch(q.CandidateIDs, id); return ok }
	if st.Staging != nil && !selected(st.Staging.Candidate) || st.Pending != nil && !selected(st.Pending.Receipt.CandidateID) {
		return false
	}
	for _, rec := range r.Receipts {
		if !selected(rec.CandidateID) {
			return false
		}
	}
	for _, rec := range r.Trimmed {
		if !selected(rec.CandidateID) {
			return false
		}
	}
	if st.Phase == "done" && !q.ReportOnly && !st.ValidReceiptOrder() {
		return false
	}
	return true
}
