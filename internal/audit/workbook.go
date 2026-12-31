package audit

import (
	"context"
	"slices"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/pkg/filecheck"
)

// WorkbookOptions requests a single whole receipt. Both byte limits
// and the maximum number of returned locations must be positive.
type WorkbookOptions struct {
	Snapshot    string                  `json:"snapshot"`
	CandidateID string                  `json:"candidate_id"`
	MaxRecord   int64                   `json:"max_record"`
	MaxExpanded int64                   `json:"max_expanded"`
	Query       filecheck.WorkbookQuery `json:"query"`
}

type WorkbookResult struct {
	JobID       string                   `json:"job_id"`
	Snapshot    string                   `json:"snapshot"`
	CandidateID string                   `json:"candidate_id"`
	Workbook    filecheck.WorkbookReport `json:"workbook"`
}

type workbookSelection struct {
	request  *c.Request
	id, hash string
	raw      []byte
}

func (w *workbookSelection) buffer() []byte { return w.raw }

// Only consider the ordinary complete delivery. Never reinterpret a
// fragment, inferred range, prefix, limited copy or carved child as a
// complete file. Do not infer the format from a name or a cached label.
func eligibleWorkbook(x *c.Candidate, q *c.Request) bool {
	if x == nil || q == nil || !slices.Contains(q.Drivers, x.Driver) || x.PrefixLimit != nil || x.AssumedZero != 0 || x.HypothesisSHA256 != "" ||
		x.NestedReportOnly || x.SelectionExcluded || x.Readable < 1 || x.Readable != x.Region.Length || !x.Region.Valid() {
		return false
	}
	if f := x.File; f != nil {
		if x.Grade != "mapped" || x.Disposition != "mapped" || x.Region.Offset != 0 || f.Size != x.Readable || f.Fragment != nil || f.RequirePartial || f.Unresolved != "" ||
			f.RequireDigest && x.CheckedSHA256 == "" || catalog.HasAssumedZero(*f) || !catalog.Allowed(*q, *f) || x.ID != catalog.FileID(x.Driver, f.Key) {
			return false
		}
	} else if !x.CarvedWhole() || x.Disposition != "complete" || x.Driver != "zip" && x.Driver != "cfb" ||
		x.CarveSpace != nil && x.CarveSpace.State != "free" || q.FreeCarvesOnly && x.CarveSpace == nil {
		return false
	}

	return true
}

// Resolve each ID exactly once, retaining only the requested entries.
// Check budgets for every copy before allocating any payload buffer.
func resolveWorkbooks(ctx context.Context, r *c.Report, q *c.Request, ids []string, maxRecord, maxRead int64) ([]int, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if len(ids) == 0 || len(ids) > MaxWorkbookBatch {
		return nil, c.ErrRange
	}
	ix := make(map[string]int, len(ids))
	for pos, id := range ids {
		if _, ok := ix[id]; ok || !safefs.Name(id) {
			return nil, c.ErrGrant
		}
		ix[id] = pos
	}
	candidates := make([]*c.Candidate, len(ids))
	for i := range r.Candidates {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		x := &r.Candidates[i]
		if pos, ok := ix[x.ID]; ok {
			if candidates[pos] != nil {
				return nil, c.ErrCorrupt
			}
			candidates[pos] = x
		}
	}
	indexes := make([]int, len(ids))
	for pos, x := range candidates {
		if !eligibleWorkbook(x, q) {
			return nil, c.ErrGrant
		}
		indexes[pos] = -1
	}
	for i, rec := range r.Receipts {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		pos, ok := ix[rec.CandidateID]
		if !ok {
			continue
		}
		if indexes[pos] >= 0 {
			return nil, c.ErrCorrupt
		}
		x := candidates[pos]
		if !rec.Verified || !job.ValidID(rec.SHA256) || rec.LimitedFrom != 0 || rec.AssumedZero != 0 ||
			rec.Logical != (c.Span{Length: x.Readable}) || rec.File != catalog.WholeName(*q, x) ||
			x.CheckedSHA256 != "" && x.CheckedSHA256 != rec.SHA256 || len(q.MatchSHA256) > 0 && !slices.Contains(q.MatchSHA256, rec.SHA256) {
			return nil, c.ErrCorrupt
		}

		indexes[pos] = i
	}
	for pos, index := range indexes {
		if index < 0 {
			return nil, c.ErrGrant
		}
		n := candidates[pos].Readable
		if n > maxRecord || n > maxRead || n > filecheck.MaxWorkbookBytes {
			return nil, c.ErrBudget
		}
		maxRead -= n
	}
	return indexes, nil
}

func (w *workbookSelection) prepare(ctx context.Context, r *c.Report, limit int64) (int, error) {
	found, e := resolveWorkbooks(ctx, r, w.request, []string{w.id}, limit, limit)
	if e != nil {
		return 0, e
	}
	i := found[0]
	w.hash = r.Receipts[i].SHA256
	w.raw = make([]byte, r.Receipts[i].Logical.Length)
	return i, nil
}

func FindWorkbook(ctx context.Context, p c.PlanSpec, g c.Grant, opt WorkbookOptions) (WorkbookResult, error) {
	var empty WorkbookResult
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if opt.MaxRecord < 1 || opt.MaxRecord > filecheck.MaxWorkbookBytes || opt.MaxExpanded < 1 || opt.MaxExpanded > filecheck.MaxWorkbookBytes || !opt.Query.Valid() {
		return empty, c.ErrRange
	}
	q := &p.Request
	if !policy.BoundPlan(p, g) || !safefs.Name(opt.CandidateID) || q.MaxRecord < 1 || q.MaxExpanded < 1 {
		return empty, c.ErrGrant
	}
	target := workbookSelection{request: q, id: opt.CandidateID}
	check, e := review(ctx, p, g, Options{Snapshot: opt.Snapshot, Limit: 1, MaxBytes: min(q.MaxRecord, opt.MaxRecord), Details: true}, &target)
	if e != nil {
		return empty, e
	}
	if check.Checked != 1 || check.Matched != 1 || len(check.Items) != 1 || check.Items[0].Kind != "ordinary" || check.Items[0].CandidateID != target.id || check.ReadBytes != int64(len(target.raw)) {
		return empty, c.ErrIdentity
	}
	report, e := filecheck.SearchWorkbookBounded(ctx, target.raw, opt.Query, min(q.MaxExpanded, opt.MaxExpanded))
	if e != nil {
		return empty, e
	}
	if report.SHA256 != target.hash || report.Bytes != check.ReadBytes {
		return empty, c.ErrIdentity
	}
	return WorkbookResult{JobID: p.ID, Snapshot: opt.Snapshot, CandidateID: target.id, Workbook: report}, nil
}
