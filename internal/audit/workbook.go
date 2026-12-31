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
func (w *workbookSelection) prepare(ctx context.Context, r *c.Report, limit int64) (int, error) {
	var found *c.Candidate
	for i := range r.Candidates {
		if e := ctx.Err(); e != nil {
			return 0, e
		}
		a := &r.Candidates[i]
		if a.ID != w.id {
			continue
		}
		if found != nil {
			return 0, c.ErrCorrupt
		}
		found = a
	}
	x := found
	q := w.request
	if x == nil || q == nil || !slices.Contains(q.Drivers, x.Driver) || x.PrefixLimit != nil || x.AssumedZero != 0 || x.HypothesisSHA256 != "" ||
		x.NestedReportOnly || x.SelectionExcluded || x.Readable < 1 || x.Readable != x.Region.Length || !x.Region.Valid() {
		return 0, c.ErrGrant
	}
	if f := x.File; f != nil {
		if x.Grade != "mapped" || x.Disposition != "mapped" || x.Region.Offset != 0 || f.Size != x.Readable || f.Fragment != nil || f.RequirePartial || f.Unresolved != "" ||
			f.RequireDigest && x.CheckedSHA256 == "" || catalog.HasAssumedZero(*f) || !catalog.Allowed(*q, *f) || x.ID != catalog.FileID(x.Driver, f.Key) {
			return 0, c.ErrGrant
		}
	} else if !x.CarvedWhole() || x.Disposition != "complete" || x.Driver != "zip" && x.Driver != "cfb" ||
		x.CarveSpace != nil && x.CarveSpace.State != "free" || q.FreeCarvesOnly && x.CarveSpace == nil {
		return 0, c.ErrGrant
	}
	index := -1
	for i, rec := range r.Receipts {
		if e := ctx.Err(); e != nil {
			return 0, e
		}
		if rec.CandidateID != w.id {
			continue
		}
		if index >= 0 || !rec.Verified || !job.ValidID(rec.SHA256) || rec.LimitedFrom != 0 || rec.AssumedZero != 0 ||
			rec.Logical != (c.Span{Length: x.Readable}) || rec.File != catalog.WholeName(*q, x) ||
			x.CheckedSHA256 != "" && x.CheckedSHA256 != rec.SHA256 || len(q.MatchSHA256) > 0 && !slices.Contains(q.MatchSHA256, rec.SHA256) {
			return 0, c.ErrCorrupt
		}
		index = i
	}
	if index < 0 {
		return 0, c.ErrGrant
	}
	if x.Readable > limit || x.Readable > filecheck.MaxWorkbookBytes {
		return 0, c.ErrBudget
	}
	w.hash = r.Receipts[index].SHA256
	w.raw = make([]byte, x.Readable)
	return index, nil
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
