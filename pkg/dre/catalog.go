package dre

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math"

	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/ledger"
)

const (
	MaxCatalogJobs    = ledger.MaxSources
	MaxCatalogRecords = ledger.MaxRecords
)

// CatalogBuild is an explicit request to write a private, immutable index in
// the trusted work directory. MaxWrite includes all temporary sort runs.
type CatalogBuild struct {
	Jobs     []VersionRef `json:"jobs"`
	MaxWrite int64        `json:"max_write"`
}

// CatalogSummary describes a historical set of whole receipts. Logical bytes
// of repeated content are not a prediction of disk space that can be freed.
type CatalogSummary struct {
	ID               string          `json:"catalog_id"`
	Size             int64           `json:"catalog_bytes"`
	Jobs             int             `json:"jobs"`
	CheckedNow       bool            `json:"checked_now"`
	Totals           InventoryTotals `json:"totals"`
	Contents         int             `json:"contents"`
	ContentBytes     int64           `json:"content_bytes"`
	DuplicateGroups  int             `json:"duplicate_groups"`
	ExtraCopies      int             `json:"extra_copies"`
	ExtraBytes       int64           `json:"extra_bytes"`
	OriginalContents int             `json:"original_contents"`
	DistinctLabels   int             `json:"distinct_labels"`
	Conflicts        int             `json:"conflicting_labels"`
}

type CatalogResult struct {
	CatalogSummary
	Written int64 `json:"written_including_sort"`
	Reused  bool  `json:"reused"`
}

// CatalogQuery reads only the catalog identified by ID. Sources, Check,
// Summary and digest selection are mutually exclusive. Copies requires a
// digest. A positive offset is always relative to the selected population.
type CatalogQuery struct {
	ID      string `json:"catalog_id"`
	Summary bool   `json:"summary,omitempty"`
	Sources bool   `json:"sources,omitempty"`
	Check   bool   `json:"check,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Copies  bool   `json:"copies,omitempty"`
	Offset  int    `json:"offset,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

type CatalogCopy struct {
	VersionRef
	Source      int    `json:"source"`
	Receipt     int    `json:"receipt"`
	Size        int64  `json:"size"`
	Grade       string `json:"grade"`
	Matched     bool   `json:"original_matched"`
	NTFSOverlap bool   `json:"ntfs_shared_mapping,omitempty"`
}

type CatalogPage struct {
	CatalogSummary
	ReadBytes       int64             `json:"read_bytes"`
	CatalogVerified bool              `json:"catalog_verified"`
	SHA256          string            `json:"sha256,omitempty"`
	Rows            int               `json:"rows"`
	Offset          int               `json:"offset"`
	Next            int               `json:"next,omitempty"`
	Items           []InventoryGroup  `json:"items,omitempty"`
	Sources         []InventorySource `json:"sources,omitempty"`
	Copies          []CatalogCopy     `json:"copies,omitempty"`
}

type catalogStream struct{ *ledger.Stream }

func (s catalogStream) whole(source, receipt int, r *Receipt, grade string, original, shared bool) error {
	k := ledger.Key{Size: r.Logical.Length}
	if !job.ValidID(r.SHA256) {
		return ErrCorrupt
	}
	if n, err := hex.Decode(k.Digest[:], []byte(r.SHA256)); err != nil || n != len(k.Digest) {
		return ErrCorrupt
	}
	l := ledger.Location{Source: source, Receipt: receipt}
	switch grade {
	case "mapped":
		l.Flags = ledger.Mapped
	case "verified":
		l.Flags = ledger.Verified
	case "structured":
		l.Flags = ledger.Structured
	default:
		return ErrCorrupt
	}
	if original {
		l.Flags |= ledger.Matched
	}
	if shared {
		l.Flags |= ledger.Shared
	}
	return s.Whole(k, l)
}
func (s catalogStream) label(path, stream string) error { return s.Label(path, stream) }

func catalogSummary(id string, size int64, n int, t InventoryTotals, v ledger.Info) (CatalogSummary, error) {
	if t.Whole != v.Whole || t.WholeBytes != v.WholeBytes || t.Labels != v.Labels || t.OriginalMatches < v.OriginalContents {
		return CatalogSummary{}, ErrCorrupt
	}
	return CatalogSummary{
		ID: id, Size: size, Jobs: n, Totals: t, Contents: v.Contents, ContentBytes: v.ContentBytes, DuplicateGroups: v.DuplicateGroups,
		ExtraCopies: t.Whole - v.Contents, ExtraBytes: t.WholeBytes - v.ContentBytes, OriginalContents: v.OriginalContents,
		DistinctLabels: v.DistinctLabels, Conflicts: v.Conflicts,
	}, nil
}

// BuildCatalog indexes one finished checkpoint at a time. Only receipt
// addresses and evidence counts enter the catalog. Neither original paths
// nor file bodies are retained. The returned ID must be saved separately.
func BuildCatalog(ctx context.Context, work string, q CatalogBuild) (CatalogResult, error) {
	var zero CatalogResult
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if len(q.Jobs) == 0 || len(q.Jobs) > MaxCatalogJobs || q.MaxWrite <= 0 || work == "" {
		return zero, ErrRange
	}
	seen := make(map[string]bool)
	for _, ref := range q.Jobs {
		if seen[ref.JobID] || !job.ValidID(ref.JobID) || ref.Snapshot != "" && !job.ValidID(ref.Snapshot) {
			return zero, ErrRange
		}
		seen[ref.JobID] = true
	}
	var p InventoryPage
	a, err := ledger.Build(ctx, work, q.MaxWrite, func(s *ledger.Stream) (json.RawMessage, error) {
		for _, ref := range q.Jobs {
			if err := p.readInventory(ctx, work, ref, catalogStream{s}); err != nil {
				return nil, err
			}
		}
		return json.Marshal(p.Sources)
	})
	if err != nil {
		return zero, err
	}
	v, err := catalogSummary(a.ID, a.Size, len(p.Sources), p.Totals, a.Info)
	if err != nil {
		return zero, err
	}
	return CatalogResult{CatalogSummary: v, Written: a.Written, Reused: a.Reused}, nil
}

func (q CatalogQuery) valid() bool {
	if !job.ValidID(q.ID) || q.Offset < 0 || q.Limit < 0 || q.Limit > 256 || q.SHA256 != "" && !job.ValidID(q.SHA256) ||
		q.Copies && q.SHA256 == "" || q.Sources && q.SHA256 != "" {
		return false
	}
	if q.Check || q.Summary {
		return q.Check != q.Summary && !q.Sources && q.SHA256 == "" && q.Limit == 0 && q.Offset == 0
	}
	return true
}

func catalogInputs(b []byte) ([]InventorySource, InventoryTotals, error) {
	var src []InventorySource
	var totals InventoryTotals
	if json.Unmarshal(b, &src) != nil || len(src) == 0 || len(src) > MaxCatalogJobs {
		return nil, totals, ErrCorrupt
	}
	seen := make(map[string]bool)
	for _, s := range src {
		t := s.Totals
		if !job.ValidID(s.JobID) || !job.ValidID(s.Snapshot) || seen[s.JobID] || s.Status != "completed" && s.Status != "partial" {
			return nil, totals, ErrCorrupt
		}
		seen[s.JobID] = true
		// Bound counters independently before adding on a 32-bit host.
		for _, v := range []int{t.Receipts, t.Whole, t.Fragments, t.Limited, t.Hypotheses, t.PrefixFragments, t.ExcludedRaw, t.ExcludedTrim, t.Structured, t.Mapped, t.Verified, t.Unplaced, t.OriginalMatches, t.SharedMapping} {
			if v < 0 || v > math.MaxInt/MaxCatalogJobs {
				return nil, totals, ErrCorrupt
			}
		}
		if t.Receipts != t.Whole+t.Fragments+t.Limited+t.Hypotheses || t.Whole != t.Mapped+t.Structured+t.Verified ||
			t.PrefixFragments > t.Fragments || t.Unplaced > t.Whole || t.OriginalMatches > t.Whole || t.SharedMapping > t.Whole || t.WholeBytes < 0 || t.Bytes < t.WholeBytes ||
			t.AssumedZero < 0 || t.AssumedZero > t.Bytes-t.WholeBytes || t.Labels < int64(t.Whole-t.Unplaced) {
			return nil, totals, ErrCorrupt
		}
		if err := totals.addInventory(t); err != nil {
			return nil, totals, err
		}
	}
	return src, totals, nil
}

func catalogRef(src []InventorySource, i, j int) bool {
	return i >= 0 && i < len(src) && j >= 0 && j < src[i].Totals.Receipts
}

func catalogGroup(g ledger.Group) InventoryGroup {
	return InventoryGroup{SHA256: hex.EncodeToString(g.Digest[:]), Size: g.Size, Copies: g.Copies, Jobs: g.Jobs, Mapped: g.Mapped, Structured: g.Structured, Verified: g.Verified,
		OriginalMatches: g.Original, SharedMapping: g.Shared, FirstSource: g.FirstSource, FirstReceipt: g.FirstReceipt}
}

func checkCatalog(ctx context.Context, r *ledger.Reader, src []InventorySource) error {
	counts := make([]InventoryTotals, len(src))
	err := r.Check(ctx, func(l ledger.Location, size int64) error {
		if !catalogRef(src, l.Source, l.Receipt) {
			return ErrCorrupt
		}
		t := &counts[l.Source]
		if size > src[l.Source].Totals.WholeBytes-t.WholeBytes {
			return ErrCorrupt
		}
		t.WholeBytes += size
		t.Whole++
		if l.Flags&ledger.Matched != 0 {
			t.OriginalMatches++
		}
		if l.Flags&ledger.Shared != 0 {
			t.SharedMapping++
		}
		switch l.Flags & ledger.GradeMask {
		case ledger.Mapped:
			t.Mapped++
		case ledger.Structured:
			t.Structured++
		case ledger.Verified:
			t.Verified++
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i, s := range src {
		t, u := s.Totals, counts[i]
		if t.WholeBytes != u.WholeBytes || t.Whole != u.Whole || t.OriginalMatches != u.OriginalMatches || t.SharedMapping != u.SharedMapping || t.Mapped != u.Mapped || t.Structured != u.Structured || t.Verified != u.Verified {
			return ErrCorrupt
		}
	}
	return nil
}

// QueryCatalog checks the manifest and every page it uses. Check additionally
// replays all group counts from all locations. Neither mode reads the jobs or
// provides evidence about the current bytes of delivered files.
func QueryCatalog(ctx context.Context, work string, q CatalogQuery) (CatalogPage, error) {
	var zero CatalogPage
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if work == "" || !q.valid() {
		return zero, ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 64
	}
	var p CatalogPage
	err := ledger.Read(ctx, work, q.ID, func(r *ledger.Reader) error {
		src, t, err := catalogInputs(r.Metadata())
		if err != nil {
			return err
		}
		p.CatalogSummary, err = catalogSummary(q.ID, r.Size(), len(src), t, r.Info())
		if err != nil {
			return err
		}
		p.Rows = p.Contents
		p.Offset = q.Offset
		p.SHA256 = q.SHA256
		switch {
		case q.Check:
			if err := checkCatalog(ctx, r, src); err != nil {
				return err
			}
			p.CatalogVerified = true
		case q.Summary:
		case q.Sources:
			p.Rows = len(src)
			i := min(q.Offset, p.Rows)
			p.Sources = src[i:min(p.Rows, i+q.Limit)]
		default:
			if err := p.selectCatalog(ctx, q, r, src); err != nil {
				return err
			}
		}
		if !q.Check && !q.Summary && p.Rows-q.Offset > q.Limit {
			p.Next = q.Offset + q.Limit
		}
		p.ReadBytes = r.ReadBytes()
		return nil
	})
	if err != nil {
		return zero, err
	}
	return p, nil
}

func (p *CatalogPage) selectCatalog(ctx context.Context, q CatalogQuery, r *ledger.Reader, src []InventorySource) error {
	lo, hi := 0, p.Contents
	if q.SHA256 != "" {
		var h [32]byte
		if _, err := hex.Decode(h[:], []byte(q.SHA256)); err != nil {
			return ErrRange
		}
		var err error
		lo, hi, err = r.Find(ctx, h)
		if err != nil {
			return err
		}
	}
	p.Rows = hi - lo
	if lo == hi {
		return nil
	}
	if q.Copies {
		return p.selectCopies(ctx, q, r, src, lo, hi)
	}
	i := lo + min(p.Rows, q.Offset)
	for ; i < hi && len(p.Items) < q.Limit; i++ {
		g, err := r.Group(ctx, i)
		if err != nil {
			return err
		}
		item := catalogGroup(g)
		if !catalogRef(src, g.FirstSource, g.FirstReceipt) || q.SHA256 != "" && item.SHA256 != q.SHA256 {
			return ErrCorrupt
		}
		p.Items = append(p.Items, item)
	}
	return nil
}

func (p *CatalogPage) selectCopies(ctx context.Context, q CatalogQuery, r *ledger.Reader, src []InventorySource, lo, hi int) error {
	first, err := r.Group(ctx, lo)
	if err != nil {
		return err
	}
	last, err := r.Group(ctx, hi-1)
	if err != nil {
		return err
	}
	p.Rows = last.Start + last.Copies - first.Start
	if p.Rows < 1 {
		return ErrCorrupt
	}
	if q.Offset >= p.Rows {
		return nil
	}
	pos := first.Start + q.Offset
	// In the unusual case of one digest with several sizes, seek directly
	// to the group containing the first requested receipt.
	end := hi
	for lo+1 < end {
		mid := lo + (end-lo)/2
		g, err := r.Group(ctx, mid)
		if err != nil {
			return err
		}
		if g.Start <= pos {
			lo = mid
		} else {
			end = mid
		}
	}
	for i := lo; i < hi && len(p.Copies) < q.Limit; i++ {
		g, err := r.Group(ctx, i)
		if err != nil {
			return err
		}
		if hex.EncodeToString(g.Digest[:]) != q.SHA256 || pos < g.Start || pos >= g.Start+g.Copies {
			return ErrCorrupt
		}
		for ; pos < g.Start+g.Copies && len(p.Copies) < q.Limit; pos++ {
			l, err := r.Location(ctx, pos)
			if err != nil {
				return err
			}
			if !catalogRef(src, l.Source, l.Receipt) {
				return ErrCorrupt
			}
			item := CatalogCopy{VersionRef: src[l.Source].VersionRef, Source: l.Source, Receipt: l.Receipt, Size: g.Size, Matched: l.Flags&ledger.Matched != 0, NTFSOverlap: l.Flags&ledger.Shared != 0}
			switch l.Flags & ledger.GradeMask {
			case ledger.Mapped:
				item.Grade = "mapped"
			case ledger.Structured:
				item.Grade = "structured"
			case ledger.Verified:
				item.Grade = "verified"
			}
			p.Copies = append(p.Copies, item)
		}
	}
	if len(p.Copies) != min(p.Rows-q.Offset, q.Limit) {
		return ErrCorrupt
	}
	return nil
}
