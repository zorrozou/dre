package dre

import (
	"context"
	"strings"

	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	MaxVersionJobs  = 8
	MaxVersionPaths = 16
)

// VersionRef identifies a saved report, not a caller-supplied chronology.
// Snapshot identifies the exact report, independently of any storage snapshot.
type VersionRef struct {
	JobID    string `json:"job_id"`
	Snapshot string `json:"snapshot,omitempty"`
}

// VersionQuery selects an exact object and/or confirmed paths, or searches
// confirmed file names. Jobs are read independently, in supplied order.
type VersionQuery struct {
	// Brief returns Hits in place of Items, preserving counts and sources.
	Brief bool `json:"brief,omitempty"`
	// Match is exclusive of Paths and Object. Only matching, confirmed
	// aliases in the original directory and selection are returned.
	Match *FileMatch `json:"match,omitempty"`
	// Object is the driver's opaque key, not a global identifier. Optional
	// Volume and Generation predicates require Object; no key implies recency.
	Object     string `json:"object,omitempty"`
	Volume     string `json:"volume,omitempty"`
	Generation string `json:"generation,omitempty"`
	// Nil selects every stream. A pointer to "" selects the unnamed stream.
	Stream  *string      `json:"stream,omitempty"`
	Status  string       `json:"status,omitempty"`
	Jobs    []VersionRef `json:"jobs"`
	Paths   []string     `json:"paths"`
	Driver  string       `json:"driver,omitempty"`
	Offset  int          `json:"offset,omitempty"`
	Limit   int          `json:"limit,omitempty"`
	Summary bool         `json:"summary,omitempty"`
}

type VersionSource struct {
	NTFSOverlapStats
	// ByOriginal counts original-file reference outcomes across all rows.
	ByOriginal     map[string]int  `json:"by_original,omitempty"`
	Unplaced       int             `json:"unplaced,omitempty"`
	StorageVersion string          `json:"storage_version,omitempty"`
	Volumes        []VersionVolume `json:"volumes,omitempty"`
	SnapshotLive   int             `json:"snapshot_live,omitempty"`
	VersionRef
	Mode   string `json:"mode"`
	Status string `json:"status"`
	Target string `json:"target,omitempty"`
	Rows   int    `json:"rows"`
	Whole  int    `json:"whole"`
}

// VersionItem identifies one candidate in one job, even if another job has
// the same file key, candidate ID or matching bytes. Paths contains only
// selected aliases within the plan's directory. No source path is used as
// an output path.
type VersionItem struct {
	// True only for observed overlap with another deleted NTFS file key.
	NTFSOverlap bool `json:"ntfs_shared_mapping,omitempty"`
	// OriginalSHA256Result reports a supplied original-file check separately
	// from receipt verification and grouping by matching delivered bytes.
	OriginalSHA256Result string `json:"original_sha256_result"`
	// NameUnconfirmed rows have no confirmed paths. PathsTruncated refers to
	// automatic alias enumeration only, after applying the original scope.
	NameUnconfirmed bool          `json:"name_unconfirmed,omitempty"`
	PathsTruncated  bool          `json:"paths_truncated,omitempty"`
	JobID           string        `json:"job_id"`
	CandidateID     string        `json:"candidate_id"`
	Driver          string        `json:"driver"`
	Key             FileKey       `json:"key"`
	Status          string        `json:"status"`
	Paths           []string      `json:"paths"`
	Size            int64         `json:"size"`
	Delivery        DeliveryState `json:"delivery"`
	ContentGroup    int           `json:"content_group,omitempty"`
	SHA256          string        `json:"sha256,omitempty"`
	File            string        `json:"file,omitempty"`
}

type VersionPage struct {
	Hits []VersionHit `json:"hits,omitempty"`
	NTFSOverlapStats
	// ByOriginal counts original-file reference outcomes across all rows.
	ByOriginal map[string]int `json:"by_original,omitempty"`
	// Unplaced counts returned objects without a confirmed name, across pages.
	Unplaced int `json:"unplaced,omitempty"`
	// SnapshotLive is a subset of Whole, restricted to live files delivered
	// from a directly selected classic or thin LVM snapshot.
	SnapshotLive int             `json:"snapshot_live,omitempty"`
	Sources      []VersionSource `json:"sources"`
	Rows         int             `json:"rows"`
	Whole        int             `json:"whole"`
	Contents     int             `json:"contents"`
	Offset       int             `json:"offset"`
	Next         int             `json:"next,omitempty"`
	Items        []VersionItem   `json:"items,omitempty"`
}

// VersionHit identifies a match by its source index and candidate ID.
// Source is zero-based in this page's Sources, including jobs with no
// matches. The input request must retain job order and snapshot pins.
// Use a full page for file keys, receipt filenames and payload digests.
type VersionHit struct {
	Source               int           `json:"source"`
	CandidateID          string        `json:"candidate_id"`
	Driver               string        `json:"driver"`
	Stream               string        `json:"stream,omitempty"`
	Status               string        `json:"status"`
	Paths                []string      `json:"paths"`
	Size                 int64         `json:"size"`
	Delivery             DeliveryState `json:"delivery"`
	ContentGroup         int           `json:"content_group,omitempty"`
	OriginalSHA256Result string        `json:"original_sha256_result"`
	NTFSOverlap          bool          `json:"ntfs_shared_mapping,omitempty"`
	NameUnconfirmed      bool          `json:"name_unconfirmed,omitempty"`
	PathsTruncated       bool          `json:"paths_truncated,omitempty"`
}

func (v *VersionPage) returned() int {
	return len(v.Items) + len(v.Hits)
}

func (v *VersionPage) appendVersion(row VersionItem, brief bool) {
	if !brief {
		v.Items = append(v.Items, row)
		return
	}
	// readVersion appends each source after all its rows.
	v.Hits = append(v.Hits, VersionHit{
		Source: len(v.Sources), CandidateID: row.CandidateID, Driver: row.Driver,
		Stream: row.Key.Stream, Status: row.Status, Paths: row.Paths, Size: row.Size,
		Delivery: row.Delivery, ContentGroup: row.ContentGroup, OriginalSHA256Result: row.OriginalSHA256Result,
		NTFSOverlap: row.NTFSOverlap, NameUnconfirmed: row.NameUnconfirmed, PathsTruncated: row.PathsTruncated,
	})
}

type versionContent struct {
	size   int64
	digest string
}

func (q VersionQuery) valid() bool {
	if q.Match != nil {
		if !q.Match.valid() || len(q.Paths) != 0 || q.Object != "" || q.Volume != "" || q.Generation != "" {
			return false
		}
	} else if q.Object == "" && (len(q.Paths) == 0 || q.Volume != "" || q.Generation != "") {
		return false
	}
	for _, key := range []string{q.Object, q.Volume, q.Generation} {
		if !f.ValidText(key, 1024) {
			return false
		}
	}
	if q.Stream != nil && !f.ValidText(*q.Stream, 1024) {
		return false
	}
	switch q.Status {
	case "", f.Live, f.Deleted, f.Historical:
	default:
		return false
	}
	if len(q.Jobs) == 0 || len(q.Jobs) > MaxVersionJobs || len(q.Paths) > MaxVersionPaths ||
		q.Limit < 0 || q.Limit > 64 || q.Offset < 0 || q.Summary && (q.Brief || q.Limit != 0 || q.Offset != 0) || q.Driver != "" && !safefs.Name(q.Driver) {
		return false
	}
	jobs := map[string]bool{}
	for _, a := range q.Jobs {
		if !job.ValidID(a.JobID) || a.Snapshot != "" && !job.ValidID(a.Snapshot) || jobs[a.JobID] {
			return false
		}
		jobs[a.JobID] = true
	}
	paths := map[string]bool{}
	total := 0
	for _, p := range q.Paths {
		if !catalog.SafePath(p) || paths[p] {
			return false
		}
		paths[p] = true
		total += len(p)
	}
	return total <= 16<<10
}

// QueryVersions opens trusted checkpoints only. Whole-file grouping uses
// the original verified receipts, never a listing, a hint or a fragment.
// Groups are local to the query. They do not imply object identity or time.
func QueryVersions(ctx context.Context, work string, q VersionQuery) (VersionPage, error) {
	var empty VersionPage
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if work == "" || !q.valid() {
		return empty, ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 16
	}
	if q.Match != nil {
		q.Match = q.Match.prepared()
	}
	groups := make(map[versionContent]int)
	result := VersionPage{Offset: q.Offset}
	for _, a := range q.Jobs {
		if e := ctx.Err(); e != nil {
			return empty, e
		}
		if e := result.readVersion(ctx, work, a, q, groups); e != nil {
			return empty, e
		}
	}
	result.Contents = len(groups)
	if !q.Summary && q.Offset < result.Rows && result.Rows-q.Offset > result.returned() {
		result.Next = q.Offset + result.returned()
	}
	return result, nil
}

func (v *VersionPage) readVersion(ctx context.Context, work string, ref VersionRef, q VersionQuery, groups map[versionContent]int) error {
	var seal string
	st, e := engine.ReadSnapshot(work, ref.JobID, &seal)
	if e != nil {
		return e
	}
	if ref.Snapshot != "" && ref.Snapshot != seal || !policy.BoundPlan(st.Plan, Grant{PlanID: ref.JobID}) {
		return ErrIdentity
	}
	if len(st.Plan.Filesystems) == 0 {
		return ErrRange
	}
	a, e := summarize(ctx, st, seal)
	if e != nil {
		return e
	}
	req := st.Plan.Request
	mode := jobMode(req)
	if !a.stats.Finished || mode == "inspection" {
		return ErrRange
	}
	if mode == "delivery" && !st.ValidReceiptOrder() {
		return ErrCorrupt
	}
	ref.Snapshot = seal
	source := VersionSource{VersionRef: ref, Mode: mode, Status: a.stats.Status}
	if req.Storage != nil {
		source.Target = req.Storage.Target
	}
	directSnapshot, e := source.volumes(req, a.report)
	if e != nil {
		return e
	}
	receipts := make(map[string]*Receipt)
	for i := range a.report.Receipts {
		r := &a.report.Receipts[i]
		receipts[r.CandidateID] = r
	}
	for i := range a.report.Candidates {
		if e := ctx.Err(); e != nil {
			return e
		}
		x := &a.report.Candidates[i]
		obj := x.File
		if obj != nil && obj.Key.StorageVersion != source.StorageVersion {
			return ErrCorrupt
		}
		if obj == nil || q.Driver != "" && q.Driver != x.Driver || obj.Status == f.Live && !req.IncludeLive {
			continue
		}
		if q.Match != nil && (!req.Selects(*x) || x.SelectionExcluded || !q.Match.allowsSize(obj.Size)) {
			continue
		}
		if q.Stream != nil && obj.Key.Stream != *q.Stream || q.Status != "" && obj.Status != q.Status {
			continue
		}
		if q.Object != "" && (q.Object != obj.Key.Object || q.Volume != "" && q.Volume != obj.Key.Volume || q.Generation != "" && q.Generation != obj.Key.Generation) {
			continue
		}
		if !validVersionObject(obj) {
			return ErrCorrupt
		}
		links, cut := q.selectLinks(req.Directory, obj.Links)
		if len(links) == 0 {
			if q.Match != nil || len(q.Paths) != 0 || req.Directory != "" {
				continue
			}
			source.Unplaced++
			v.Unplaced++
		}
		d := a.deliveries[i]
		row := VersionItem{OriginalSHA256Result: originalResult(a.report.Summary, *x), NameUnconfirmed: len(links) == 0, PathsTruncated: cut, JobID: ref.JobID, CandidateID: x.ID, Driver: x.Driver, Key: obj.Key, Status: obj.Status, Paths: links, Size: obj.Size, Delivery: d}
		if !source.NTFSOverlapIncomplete && a.deleted.NTFSOverlapIncomplete && x.Driver == "ntfs" && obj.Status == f.Deleted {
			source.NTFSOverlapIncomplete = true
			v.NTFSOverlapIncomplete = true
		}
		if a.deleted.overlaps(i) {
			row.NTFSOverlap = true
			source.NTFSOverlap++
			v.NTFSOverlap++
		}
		if source.ByOriginal == nil {
			source.ByOriginal = make(map[string]int)
		}
		if v.ByOriginal == nil {
			v.ByOriginal = make(map[string]int)
		}
		source.ByOriginal[row.OriginalSHA256Result]++
		v.ByOriginal[row.OriginalSHA256Result]++
		if d.Whole {
			r := receipts[x.ID]
			if mode != "delivery" || r == nil || d.Receipts != 1 || r.Logical.Offset != 0 || r.Logical.Length != obj.Size || !safefs.OutputName(r.File) || !catalog.Allowed(req, *obj) {
				return ErrCorrupt
			}
			key := versionContent{obj.Size, r.SHA256}
			if groups[key] == 0 {
				groups[key] = len(groups) + 1
			}
			row.ContentGroup = groups[key]
			row.SHA256 = r.SHA256
			row.File = r.File
			if directSnapshot && obj.Status == f.Live {
				source.SnapshotLive++
				v.SnapshotLive++
			}
			source.Whole++
			v.Whole++
		}
		if !q.Summary && v.Rows >= q.Offset && v.returned() < q.Limit {
			v.appendVersion(row, q.Brief)
		}
		v.Rows++
		source.Rows++
	}
	v.Sources = append(v.Sources, source)
	return nil
}

func validVersionObject(o *Object) bool {
	k := o.Key
	if k.Volume == "" || k.Object == "" || len(o.Links) > 1024 || o.Status != f.Live && o.Status != f.Deleted && o.Status != f.Historical {
		return false
	}
	for _, s := range []string{k.Volume, k.StorageVersion, k.Tree, k.Snapshot, k.Object, k.Generation, k.Stream} {
		if !f.ValidText(s, 1024) {
			return false
		}
	}
	return true
}
func (q VersionQuery) selectLinks(directory string, links []f.Link) ([]string, bool) {
	if len(q.Paths) > 0 {
		return q.matching(directory, links), false
	}
	names := make([]string, 0)
	seen := make(map[string]bool)
	used := 0
	for _, link := range links {
		p := link.Path
		if !catalog.Confirmed(link) || directory != "" && !strings.HasPrefix(p, directory+"/") || seen[p] {
			continue
		}
		if q.Match != nil && !q.Match.allowsPath(p) {
			continue
		}
		if len(names) >= MaxVersionPaths || used+len(p) > 16<<10 {
			return names, true
		}
		seen[p] = true
		names = append(names, p)
		used += len(p)
	}
	return names, false
}

func (q VersionQuery) matching(directory string, links []f.Link) []string {
	var found []string
	for _, path := range q.Paths {
		if directory != "" && !strings.HasPrefix(path, directory+"/") {
			continue
		}
		for _, link := range links {
			if link.Path == path && catalog.Confirmed(link) {
				found = append(found, path)
				break
			}
		}
	}
	return found
}
