package compare

import (
	"cmp"
	"context"
	"math"
	"slices"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/safefs"
)

// Options affects presentation only. Totals always cover both complete reports.
type Options struct {
	Offset  int  `json:"offset"`
	Limit   int  `json:"limit"`
	Summary bool `json:"summary,omitempty"`
}

// Bytes partitions verified receipt coverage. Equal and Different refer
// only to matching interval boundaries. SHA-256 of a full receipt cannot
// establish whether part of another receipt has the same bytes.
type Bytes struct {
	Added      int64 `json:"added"`
	Removed    int64 `json:"removed"`
	Equal      int64 `json:"equal_hash"`
	Different  int64 `json:"different_hash"`
	Unresolved int64 `json:"overlap_unchecked"`
}

type Totals struct {
	Hypotheses  int   `json:"hypotheses,omitempty"`
	AssumedZero int64 `json:"inferred_zero_bytes,omitempty"`
	Candidates  int   `json:"candidates"`
	Delivered   int   `json:"delivered_candidates"`
	Files       int   `json:"receipts"`
	Written     int64 `json:"written"`
	Whole       int   `json:"whole"`
}

type Counts struct {
	Before        Totals `json:"before"`
	After         Totals `json:"after"`
	Bytes         Bytes  `json:"bytes"`
	NewlyWhole    int    `json:"newly_whole"`
	NoLongerWhole int    `json:"no_longer_whole"`
}

type Delivery struct {
	SelectionExcluded bool   `json:"selection_excluded,omitempty"`
	CopyLimited       bool   `json:"copy_limited,omitempty"`
	TrimFiles         int    `json:"trim_files,omitempty"`
	TrimWritten       int64  `json:"trim_written,omitempty"`
	AssumedZero       int64  `json:"inferred_zero_bytes,omitempty"`
	Grade             string `json:"grade"`
	Disposition       string `json:"disposition"`
	Receipts          int    `json:"receipts"`
	Written           int64  `json:"written"`
	Whole             bool   `json:"whole"`
}

type Row struct {
	Candidate string    `json:"candidate_id"`
	Driver    string    `json:"driver"`
	Before    *Delivery `json:"before,omitempty"`
	After     *Delivery `json:"after,omitempty"`
	Bytes     Bytes     `json:"bytes"`
	Added     []c.Span  `json:"added_ranges,omitempty"`
	Removed   []c.Span  `json:"removed_ranges,omitempty"`
	Truncated bool      `json:"ranges_truncated,omitempty"`
}

type Page struct {
	Before  string     `json:"before_job"`
	After   string     `json:"after_job"`
	Members []Addition `json:"members_added,omitempty"`
	Counts  Counts     `json:"counts"`
	Rows    int        `json:"rows"`
	Offset  int        `json:"offset"`
	Next    int        `json:"next,omitempty"`
	Items   []Row      `json:"items,omitempty"`
}

type entry struct {
	planned      int64
	plannedFiles int
	x            *c.Candidate
	window       c.Span
	receipts     []c.Receipt
	delivery     Delivery
}

func inventory(ctx context.Context, r c.Report, q c.Request) (map[string]*entry, Totals, error) {
	return inspect(ctx, r, q, false)
}

// inspect shares the receipt and interval checks between a final comparison
// and an in-flight snapshot. During export some candidates may have no
// receipts yet or a proper subset of their separately published fragments.
func inspect(ctx context.Context, r c.Report, q c.Request, pending bool) (map[string]*entry, Totals, error) {
	// A block map has no object identity. Do not present two block
	// collections as equivalent empty sets of recovered files.
	if q.RawBlockSize != 0 || r.RawFragments != nil {
		return nil, Totals{}, c.ErrGrant
	}
	entries := make(map[string]*entry, len(r.Candidates))
	var zero Totals
	for i := range r.Candidates {
		if e := ctx.Err(); e != nil {
			return nil, zero, e
		}
		x := &r.Candidates[i]
		if !safefs.Name(x.ID) || x.Driver == "" || x.ViewID == "" || entries[x.ID] != nil {
			return nil, zero, c.ErrCorrupt
		}
		window := c.Span{Length: x.Region.Length}
		if x.AssumedZero != 0 || x.HypothesisSHA256 != "" || x.Grade == "hypothesis" || x.File != nil && catalog.HasAssumedZero(*x.File) {
			if !catalog.ValidHypothesis(q, *x) || x.Disposition != "hypothesis" && x.Disposition != "withheld" {
				return nil, zero, c.ErrCorrupt
			}
		}
		if f := x.File; f != nil {
			if f.Size < 0 || x.Region.Offset != 0 || x.Region.Length != f.Size || x.StorageVersion != f.Key.StorageVersion || catalog.FileID(x.Driver, f.Key) != x.ID {
				return nil, zero, c.ErrCorrupt
			}
			if f.Fragment != nil {
				if !f.Fragment.Valid() || f.Fragment.Length != f.Size {
					return nil, zero, c.ErrCorrupt
				}
				window = *f.Fragment
			}
		} else if !x.Region.Valid() {
			return nil, zero, c.ErrCorrupt
		}
		entries[x.ID] = &entry{x: x, window: window, delivery: Delivery{SelectionExcluded: x.SelectionExcluded, Grade: x.Grade, Disposition: x.Disposition}}
	}
	if err := applyCopyLimit(r, q, entries, pending); err != nil {
		return nil, zero, err
	}
	var clipped int64
	for _, rec := range r.Trimmed {
		if err := ctx.Err(); err != nil {
			return nil, zero, err
		}
		e := entries[rec.CandidateID]
		if e == nil || e.x.SelectionExcluded || !q.Trim || !rec.Verified || !rec.Logical.Valid() || !e.window.Contains(rec.Logical) || rec.Logical.Length > math.MaxInt64-clipped {
			return nil, zero, c.ErrCorrupt
		}
		e.delivery.TrimFiles++
		e.delivery.TrimWritten += rec.Logical.Length
		clipped += rec.Logical.Length
	}
	if clipped != r.Summary.TrimWritten || r.Summary.TrimFiles != len(r.Trimmed) {
		return nil, zero, c.ErrCorrupt
	}
	t := Totals{Candidates: len(entries), Files: len(r.Receipts)}
	seen := make(map[string]bool)
	for _, rec := range r.Receipts {
		if err := ctx.Err(); err != nil {
			return nil, zero, err
		}
		e := entries[rec.CandidateID]
		if e == nil || rec.AssumedZero != e.x.AssumedZero || !rec.Verified || !job.ValidID(rec.SHA256) || !safefs.DeliveryName(rec.File) || seen[rec.File] {
			return nil, zero, c.ErrCorrupt
		}
		seen[rec.File] = true
		if p := e.x.PrefixLimit; p != nil && (!rec.Logical.Valid() || rec.Logical.End() > p.Bytes) {
			return nil, zero, c.ErrCorrupt
		}
		if !e.window.Contains(rec.Logical) && !(e.window.Length == 0 && rec.Logical == (c.Span{})) {
			return nil, zero, c.ErrCorrupt
		}
		if t.Written > math.MaxInt64-rec.Logical.Length {
			return nil, zero, c.ErrCorrupt
		}
		t.Written += rec.Logical.Length
		if rec.AssumedZero > 0 {
			if rec.AssumedZero > rec.Logical.Length || rec.SHA256 != e.x.HypothesisSHA256 {
				return nil, zero, c.ErrCorrupt
			}
			t.AssumedZero += rec.AssumedZero
			t.Hypotheses++
			e.delivery.AssumedZero += rec.AssumedZero
		}
		e.receipts = append(e.receipts, rec)
		e.delivery.Receipts++
		e.delivery.Written += rec.Logical.Length
	}
	if t.Written != r.Summary.Written-r.Summary.TrimWritten || t.Hypotheses != r.Summary.Hypotheses || t.AssumedZero != r.Summary.AssumedZero {
		return nil, zero, c.ErrCorrupt
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, zero, err
		}
		suppressed := e.x.SelectionExcluded || e.x.NestedReportOnly || e.x.Correlation != nil && e.x.Correlation.DeliverVia != "" && e.x.Correlation.DeliverVia != e.x.ID
		if len(e.receipts) == 0 {
			if !pending && e.delivery.Disposition != "withheld" && !suppressed && !(e.delivery.CopyLimited && e.plannedFiles == 0) {
				return nil, zero, c.ErrCorrupt
			}
			continue
		}
		observed := e.delivery.Written - e.delivery.AssumedZero
		expected := e.x.Readable
		if !catalog.ValidPrefix(q.CarveFilter, e.x) {
			return nil, zero, c.ErrCorrupt
		}
		if p := e.x.PrefixLimit; p != nil {
			expected = p.Eligible
		}
		if e.delivery.CopyLimited {
			expected = e.planned
		}
		if suppressed || observed != expected && !(pending && e.x.Disposition == "fragments" && observed < expected) {
			return nil, zero, c.ErrCorrupt
		}
		t.Delivered++
		slices.SortFunc(e.receipts, func(a, b c.Receipt) int { return cmp.Compare(a.Logical.Offset, b.Logical.Offset) })
		for i := 1; i < len(e.receipts); i++ {
			if e.window.Length == 0 || e.receipts[i-1].Logical.End() > e.receipts[i].Logical.Offset {
				return nil, zero, c.ErrCorrupt
			}
		}
		switch e.x.Disposition {
		case "complete", "mapped":
			if e.x.File == nil {
				if e.x.Disposition != "complete" || !e.x.CarvedWhole() {
					return nil, zero, c.ErrCorrupt
				}
			} else if e.x.Disposition != "mapped" || e.x.Grade != "mapped" {
				return nil, zero, c.ErrCorrupt
			}
			if e.delivery.CopyLimited {
				if len(e.receipts) != 1 || e.receipts[0].LimitedFrom != e.window.Length || e.receipts[0].Logical.Offset != e.window.Offset || e.delivery.Written >= e.window.Length {
					return nil, zero, c.ErrCorrupt
				}
				break
			}
			if len(e.receipts) != 1 || e.receipts[0].Logical != e.window || e.x.File != nil && e.x.File.Fragment != nil {
				return nil, zero, c.ErrCorrupt
			}
			e.delivery.Whole = true
			t.Whole++
		case "hypothesis":
			if len(e.receipts) != 1 || e.receipts[0].Logical != e.window || e.delivery.AssumedZero == 0 {
				return nil, zero, c.ErrCorrupt
			}
		case "fragments":
			if e.x.Grade != "partial" || e.window.Length == 0 {
				return nil, zero, c.ErrCorrupt
			}
		default:
			return nil, zero, c.ErrCorrupt
		}
	}
	return entries, t, nil
}

func sameKey(a, b *entry) bool {
	u, v := a.x, b.x
	if u.Driver != v.Driver || u.ViewID != v.ViewID || u.StorageVersion != v.StorageVersion || u.Region != v.Region || a.window != b.window {
		return false
	}
	if u.File == nil || v.File == nil {
		return u.File == v.File
	}
	return u.File.Key == v.File.Key && u.File.Status == v.File.Status && (u.File.Fragment == nil) == (v.File.Fragment == nil)
}

func record(list *[]c.Span, at, end int64, cut *bool) {
	if at >= end {
		return
	}
	a := *list
	if len(a) > 0 && a[len(a)-1].End() == at {
		a[len(a)-1].Length = end - a[len(a)-1].Offset
	} else if len(a) < 16 {
		*list = append(a, c.Span{Offset: at, Length: end - at})
	} else {
		*cut = true
	}
}

// subtract walks two non-overlapping sorted lists in linear time.
func subtract(a, b []c.Receipt, list *[]c.Span, cut *bool, common *Bytes) int64 {
	var count int64
	j := 0
	for _, x := range a {
		start, end := x.Logical.Offset, x.Logical.End()
		for j < len(b) && b[j].Logical.End() <= start {
			j++
		}
		for k := j; k < len(b) && b[k].Logical.Offset < end; k++ {
			y := b[k]
			lo, hi := max(start, y.Logical.Offset), min(end, y.Logical.End())
			if hi <= lo {
				continue
			}
			count += lo - start
			record(list, start, lo, cut)
			if common != nil {
				switch {
				case x.Logical != y.Logical:
					common.Unresolved += hi - lo
				case x.SHA256 == y.SHA256:
					common.Equal += hi - lo
				default:
					common.Different += hi - lo
				}
			}
			start = hi
		}
		count += end - start
		record(list, start, end, cut)
	}
	return count
}

func difference(id string, old, now *entry) (Row, error) {
	d := Row{Candidate: id}
	var a, b []c.Receipt
	if old != nil {
		d.Driver = old.x.Driver
		d.Before = &old.delivery
		a = old.receipts
	}
	if now != nil {
		d.Driver = now.x.Driver
		d.After = &now.delivery
		b = now.receipts
	}
	if old != nil && now != nil && !sameKey(old, now) {
		return Row{}, c.ErrIdentity
	}
	d.Bytes.Added = subtract(b, a, &d.Added, &d.Truncated, &d.Bytes)
	d.Bytes.Removed = subtract(a, b, &d.Removed, &d.Truncated, nil)
	return d, nil
}

func Build(ctx context.Context, a, b *job.State, q Options) (Page, error) {
	var empty Page
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if q.Offset < 0 || q.Limit < 0 || q.Limit > 256 || q.Summary && (q.Offset != 0 || q.Limit != 0) {
		return empty, c.ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 64
	}
	for _, st := range []*job.State{a, b} {
		if err := validate(st); err != nil {
			return empty, err
		}
	}
	added, err := scope(a, b)
	if err != nil {
		return empty, err
	}
	before, first, err := inventory(ctx, a.Report, a.Plan.Request)
	if err != nil {
		return empty, err
	}
	after, last, err := inventory(ctx, b.Report, b.Plan.Request)
	if err != nil {
		return empty, err
	}
	ids := make([]string, 0, len(before)+len(after))
	for id := range before {
		ids = append(ids, id)
	}
	for id := range after {
		if before[id] == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if q.Offset > len(ids) {
		return empty, c.ErrRange
	}
	p := Page{Before: a.Plan.ID, After: b.Plan.ID, Members: added, Offset: q.Offset, Rows: len(ids)}
	t := &p.Counts
	t.Before, t.After = first, last
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		d, e := difference(id, before[id], after[id])
		if e != nil {
			return empty, e
		}
		if d.After != nil && d.After.Whole && (d.Before == nil || !d.Before.Whole) {
			t.NewlyWhole++
		}
		if d.Before != nil && d.Before.Whole && (d.After == nil || !d.After.Whole) {
			t.NoLongerWhole++
		}
		t.Bytes.Added += d.Bytes.Added
		t.Bytes.Removed += d.Bytes.Removed
		t.Bytes.Different += d.Bytes.Different
		t.Bytes.Equal += d.Bytes.Equal
		t.Bytes.Unresolved += d.Bytes.Unresolved
		if !q.Summary && i >= q.Offset && len(p.Items) < q.Limit {
			p.Items = append(p.Items, d)
		}
	}
	if next := q.Offset + len(p.Items); !q.Summary && next < len(ids) {
		p.Next = next
	}
	return p, nil
}
