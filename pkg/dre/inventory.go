package dre

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
)

// Inventory bounds apply to one query. Crossing any of them returns no page.
const (
	MaxInventoryJobs       = 128
	MaxInventoryGroups     = 1 << 19
	MaxInventoryLabels     = 1 << 19
	MaxInventoryLabelBytes = 32 << 20
)

// InventoryQuery compares finished delivery checkpoints in caller order.
// Token pins the ordered jobs, their snapshots and the row predicate. Required
// at positive offsets. DuplicatesOnly never changes the population totals.
type InventoryQuery struct {
	Jobs           []VersionRef `json:"jobs"`
	Token          string       `json:"token,omitempty"`
	DuplicatesOnly bool         `json:"duplicates_only,omitempty"`
	Summary        bool         `json:"summary,omitempty"`
	Offset         int          `json:"offset,omitempty"`
	Limit          int          `json:"limit,omitempty"`
}

// InventoryTotals counts historical writes. Whole deliveries partition into
// mapped, structured and verified. Original matching is an independent axis.
// PrefixFragments is a subset of Fragments, not an additional receipt class.
// Labels count confirmed (path, stream) pairs once per whole delivery.
type InventoryTotals struct {
	Receipts        int   `json:"receipts"`
	Bytes           int64 `json:"bytes"`
	Whole           int   `json:"whole"`
	WholeBytes      int64 `json:"whole_bytes"`
	Fragments       int   `json:"fragments"`
	PrefixFragments int   `json:"prefix_fragments"`
	Limited         int   `json:"limited"`
	Hypotheses      int   `json:"hypotheses"`
	AssumedZero     int64 `json:"inferred_zero_bytes"`
	ExcludedRaw     int   `json:"excluded_raw_files"`
	ExcludedTrim    int   `json:"excluded_trim_files"`
	Mapped          int   `json:"mapped"`
	Structured      int   `json:"structured"`
	Verified        int   `json:"verified"`
	OriginalMatches int   `json:"original_matches"`
	Unplaced        int   `json:"without_confirmed_label"`
	Labels          int64 `json:"confirmed_labels"`
	SharedMapping   int   `json:"ntfs_shared_mapping_whole"`
	Incomplete      bool  `json:"ntfs_overlap_incomplete,omitempty"`
}

// InventorySource includes the resolved snapshot even for empty jobs.
type InventorySource struct {
	VersionRef
	Status string          `json:"status"`
	Totals InventoryTotals `json:"totals"`
}

// InventoryGroup combines whole deliveries by (length, SHA-256). The first
// match is an address into Sources and its ordinary receipts, both zero-based.
// It is not a preferred copy. Evidence never transfers to the other copies.
type InventoryGroup struct {
	SHA256          string `json:"sha256"`
	Size            int64  `json:"size"`
	Copies          int    `json:"copies"`
	Jobs            int    `json:"jobs"`
	Mapped          int    `json:"mapped"`
	Structured      int    `json:"structured"`
	Verified        int    `json:"verified"`
	OriginalMatches int    `json:"original_matches"`
	SharedMapping   int    `json:"ntfs_shared_mapping_whole"`
	FirstSource     int    `json:"first_source"`
	FirstReceipt    int    `json:"first_receipt"`
}

// InventoryPage never exposes original names. Conflicts count labels with
// more than one whole content, regardless of volume, version or source job.
type InventoryPage struct {
	Sources          []InventorySource `json:"sources"`
	Token            string            `json:"token"`
	CheckedNow       bool              `json:"checked_now"`
	Totals           InventoryTotals   `json:"totals"`
	Contents         int               `json:"contents"`
	ContentBytes     int64             `json:"content_bytes"`
	DuplicateGroups  int               `json:"duplicate_groups"`
	ExtraCopies      int               `json:"extra_copies"`
	ExtraBytes       int64             `json:"extra_bytes"`
	OriginalContents int               `json:"original_contents"`
	DistinctLabels   int               `json:"distinct_labels"`
	Conflicts        int               `json:"conflicting_labels"`
	DuplicatesOnly   bool              `json:"duplicates_only,omitempty"`
	Rows             int               `json:"rows"`
	Offset           int               `json:"offset"`
	Next             int               `json:"next,omitempty"`
	Items            []InventoryGroup  `json:"items,omitempty"`
}

func (q InventoryQuery) valid() bool {
	if q.Limit < 0 || q.Limit > 256 || q.Offset < 0 || q.Summary && (q.Offset != 0 || q.Limit != 0) ||
		q.Token != "" && !job.ValidID(q.Token) || q.Offset > 0 && q.Token == "" || len(q.Jobs) == 0 || len(q.Jobs) > MaxInventoryJobs {
		return false
	}
	seen := make(map[string]bool, len(q.Jobs))
	for _, ref := range q.Jobs {
		if !job.ValidID(ref.JobID) || ref.Snapshot != "" && !job.ValidID(ref.Snapshot) || seen[ref.JobID] {
			return false
		}
		seen[ref.JobID] = true
	}
	return true
}

func (p *InventoryPage) token() string {
	h := sha256.New()
	h.Write([]byte("dre/inventory/1\n"))
	if p.DuplicatesOnly {
		h.Write([]byte("duplicates\n"))
	}
	for _, s := range p.Sources {
		// Both fields have a fixed width. Tokens bind pages, not permissions.
		h.Write([]byte(s.JobID))
		h.Write([]byte(s.Snapshot))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// QueryInventory reads one trusted checkpoint at a time without touching any
// source or output. Use Verify for current bytes. A failed or cancelled query
// never returns the successful prefix of a multi-job inventory.
func QueryInventory(ctx context.Context, work string, q InventoryQuery) (InventoryPage, error) {
	var zero InventoryPage
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if work == "" || !q.valid() {
		return zero, ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 64
	}
	idx := newMemoryInventory()
	p := InventoryPage{Offset: q.Offset, DuplicatesOnly: q.DuplicatesOnly}
	for _, ref := range q.Jobs {
		if err := p.readInventory(ctx, work, ref, idx); err != nil {
			return zero, err
		}
	}
	p.Token = p.token()
	if q.Token != "" && q.Token != p.Token {
		return zero, ErrIdentity
	}
	if err := idx.page(ctx, q, &p); err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return p, nil
}

// inventorySink receives only validated whole receipts and scoped links.
// A label always refers to the last whole receipt submitted.
type inventorySink interface {
	whole(source, receipt int, r *Receipt, grade string, original, shared bool) error
	label(path, stream string) error
}

func (p *InventoryPage) readInventory(ctx context.Context, work string, ref VersionRef, out inventorySink) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var seal string
	st, err := engine.ReadSnapshot(work, ref.JobID, &seal)
	if err != nil {
		return err
	}
	if ref.Snapshot != "" && ref.Snapshot != seal || !policy.BoundPlan(st.Plan, Grant{PlanID: ref.JobID}) || st.Report.Summary.JobID != ref.JobID {
		return ErrIdentity
	}
	if jobMode(st.Plan.Request) != "delivery" {
		return ErrRange
	}
	a, err := summarize(ctx, st, seal)
	if err != nil {
		return err
	}
	if !a.stats.Finished || a.stats.Publishing {
		return ErrRange
	}
	if !st.ValidReceiptOrder() {
		return ErrCorrupt
	}
	ref.Snapshot = seal
	src := InventorySource{VersionRef: ref, Status: a.stats.Status}
	if err := a.inventory(ctx, len(p.Sources), out, &src.Totals); err != nil {
		return err
	}
	if err := p.Totals.addInventory(src.Totals); err != nil {
		return err
	}
	p.Sources = append(p.Sources, src)
	return nil
}

func (t *InventoryTotals) addInventory(v InventoryTotals) error {
	// All byte subsets are nonnegative and bounded by ordinary receipt bytes.
	// Per-job checkpoint and job-count limits bound all non-label counts.
	if v.Bytes < 0 || v.Bytes > math.MaxInt64-t.Bytes || v.Labels < 0 || v.Labels > math.MaxInt64-t.Labels {
		return ErrBudget
	}
	t.Receipts += v.Receipts
	t.Bytes += v.Bytes
	t.Whole += v.Whole
	t.WholeBytes += v.WholeBytes
	t.Fragments += v.Fragments
	t.PrefixFragments += v.PrefixFragments
	t.Limited += v.Limited
	t.Hypotheses += v.Hypotheses
	t.AssumedZero += v.AssumedZero
	t.ExcludedRaw += v.ExcludedRaw
	t.ExcludedTrim += v.ExcludedTrim
	t.Mapped += v.Mapped
	t.Structured += v.Structured
	t.Verified += v.Verified
	t.OriginalMatches += v.OriginalMatches
	t.Unplaced += v.Unplaced
	t.Labels += v.Labels
	t.SharedMapping += v.SharedMapping
	t.Incomplete = t.Incomplete || v.Incomplete
	return nil
}

func (a snapshot) inventory(ctx context.Context, source int, out inventorySink, t *InventoryTotals) error {
	req := a.plan.Request
	t.ExcludedTrim = a.stats.TrimFiles
	t.ExcludedRaw = a.stats.RawFiles
	t.Incomplete = a.stats.NTFSOverlapIncomplete
	index := make(map[string]int, len(a.report.Candidates))
	for i := range a.report.Candidates {
		index[a.report.Candidates[i].ID] = i
	}
	for n := range a.report.Receipts {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := &a.report.Receipts[n]
		i, ok := index[r.CandidateID]
		if !ok || i >= len(a.deliveries) || !r.Verified {
			return ErrCorrupt
		}
		x, d := &a.report.Candidates[i], a.deliveries[i]
		if !req.Selects(*x) || x.SelectionExcluded || x.File != nil && (!catalog.Allowed(req, *x.File) || !validVersionObject(x.File)) {
			return ErrCorrupt
		}
		t.Receipts++
		t.Bytes += r.Logical.Length
		if !d.Whole {
			switch {
			case r.AssumedZero > 0:
				t.Hypotheses++
				t.AssumedZero += r.AssumedZero
			case r.LimitedFrom > 0:
				t.Limited++
			default:
				t.Fragments++
				if x.PrefixLimit != nil {
					t.PrefixFragments++
				}
			}
			continue
		}
		if d.Receipts != 1 || r.Logical.Offset != 0 || r.Logical.Length != x.Region.Length || r.AssumedZero != 0 || r.LimitedFrom != 0 {
			return ErrCorrupt
		}
		matched := len(req.MatchSHA256) > 0
		if matched {
			if _, ok := slices.BinarySearch(req.MatchSHA256, r.SHA256); !ok || x.CheckedSHA256 != r.SHA256 || originalResult(a.report.Summary, *x) != "matched" {
				return ErrCorrupt
			}
			t.OriginalMatches++
		} else if x.CheckedSHA256 != "" {
			return ErrCorrupt
		}
		shared := a.deleted.overlaps(i)
		if shared {
			t.SharedMapping++
		}
		t.Whole++
		t.WholeBytes += r.Logical.Length
		switch x.Grade {
		case "mapped":
			t.Mapped++
		case "structured":
			t.Structured++
		case "verified":
			t.Verified++
		default:
			return ErrCorrupt
		}
		if err := out.whole(source, n, r, x.Grade, matched, shared); err != nil {
			return err
		}
		count, err := inventoryLabels(x.File, req.Directory, out)
		if err != nil {
			return err
		}
		if count == 0 {
			t.Unplaced++
		}
		t.Labels += int64(count)
	}
	if t.OriginalMatches > a.stats.DigestMatches || t.Whole != a.stats.Whole || t.Bytes != a.stats.Written-a.stats.RawWritten-a.stats.TrimWritten {
		return ErrCorrupt
	}
	return ctx.Err()
}

func inventoryLabels(o *Object, directory string, out inventorySink) (int, error) {
	if o == nil {
		return 0, nil
	}
	seen := make(map[string]bool)
	for _, link := range o.Links {
		p := link.Path
		if !catalog.Confirmed(link) || directory != "" && !strings.HasPrefix(p, directory+"/") || seen[p] {
			continue
		}
		seen[p] = true
		if err := out.label(p, o.Key.Stream); err != nil {
			return 0, err
		}
	}
	return len(seen), nil
}
