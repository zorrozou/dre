package audit

import (
	"context"
	"os"
	"strings"

	"github.com/zorrozou/dre/internal/compare"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/internal/source"
)

// Verify reads only the approved job and its recorded output root.
// Results attest to a single pass over the requested files. They do
// not upgrade the evidence for a candidate or claim a coherent snapshot
// of an independently writable directory.
func Verify(ctx context.Context, p c.PlanSpec, g c.Grant, opt Options) (Result, error) {
	return review(ctx, p, g, opt, nil)
}

// receiptSelection resolves and bounds one ordinary receipt after the
// complete job and its delivery list have been validated.
type receiptSelection interface {
	prepare(context.Context, *c.Report, int64) (int, error)
	buffer() []byte
}

func review(ctx context.Context, p c.PlanSpec, g c.Grant, opt Options, target receiptSelection) (Result, error) {
	if target == nil {
		return reviewPicked(ctx, p, g, opt, nil)
	}
	return reviewPicked(ctx, p, g, opt, func(ctx context.Context, r *c.Report, limit int64) (map[int][]byte, error) {
		i, e := target.prepare(ctx, r, limit)
		if e != nil {
			return nil, e
		}
		if target.buffer() == nil {
			return nil, c.ErrCorrupt
		}
		return map[int][]byte{i: target.buffer()}, nil
	})
}

// A selection is made only after checking the full receipt set. A nil
// buffer at a selected index verifies a copy without retaining its data.
type receiptPicker func(context.Context, *c.Report, int64) (map[int][]byte, error)

func reviewPicked(ctx context.Context, p c.PlanSpec, g c.Grant, opt Options, pick receiptPicker) (Result, error) {
	var empty Result
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if opt.Offset < 0 || opt.Limit < 0 || opt.Limit > MaxDetails || opt.MaxBytes < 0 {
		return empty, c.ErrRange
	}
	if !job.ValidID(opt.Snapshot) || !policy.BoundPlan(p, g) {
		return empty, c.ErrGrant
	}
	q := p.Request
	if q.Output == "" || p.OutputObject == "" || q.Output == q.Work || q.ListOnly || q.ReportOnly || q.InspectMD || q.InspectLVM || q.InspectDirectories || q.InodeInspection() || q.InspectAllocation.Valid() || q.ProbeBackups || len(q.ProbeBlockSizes) != 0 || q.FindVolumes || q.LayoutOnly {
		return empty, c.ErrGrant
	}
	store, e := job.OpenReview(q.Work, p.WorkObject, p.ID)
	if e != nil {
		return empty, e
	}
	defer store.Close()
	var seal string
	st, e := store.LoadWithDigest(p.ID, &seal)
	if e != nil {
		return empty, e
	}
	if seal != opt.Snapshot || !policy.BoundPlan(st.Plan, g) {
		return empty, c.ErrIdentity
	}
	r := &st.Report
	s := &r.Summary
	if st.Phase != "done" || s.Status != "completed" && s.Status != "partial" || s.ListOnly || s.ReportOnly || st.Batch != nil || st.Pending != nil || st.Staging != nil || st.Cleanup != "" {
		return empty, c.ErrGrant
	}
	if !st.ValidReceiptOrder() {
		return empty, c.ErrCorrupt
	}
	if _, _, e = compare.Snapshot(ctx, st); e != nil {
		return empty, e
	}
	var raw []c.Receipt
	if r.RawFragments != nil {
		raw = r.RawFragments.Receipts
	}
	list := []struct {
		kind  string
		items []c.Receipt
	}{
		{"ordinary", r.Receipts}, {"raw", raw}, {"trimmed", r.Trimmed},
	}
	total := len(r.Receipts) + len(raw) + len(r.Trimmed)
	if opt.Offset > total || opt.Offset == total && total != 0 {
		return empty, c.ErrRange
	}
	// Check all groups and all filenames even when only one page will
	// be read. A checkpoint cannot supply arbitrary file components.
	names := make(map[string]bool, total)
	var planned int64
	for _, group := range list {
		for _, rec := range group.items {
			if e := ctx.Err(); e != nil {
				return empty, e
			}
			if names[rec.File] || !safefs.OutputName(rec.File) || !safefs.Name(rec.CandidateID) || !rec.Verified || !job.ValidID(rec.SHA256) ||
				rec.Logical != (c.Span{}) && !rec.Logical.Valid() || rec.Logical.Length > s.Written-planned || group.kind != "ordinary" && rec.LimitedFrom != 0 {
				return empty, c.ErrCorrupt
			}
			names[rec.File] = true
			planned += rec.Logical.Length
		}
	}
	if planned != s.Written {
		return empty, c.ErrCorrupt
	}
	result := Result{JobID: p.ID, Snapshot: seal, Total: total, TotalBytes: planned, Offset: opt.Offset, ByKind: map[string]int{}, Issues: map[string]int{}}
	var picked map[int][]byte
	if pick != nil {
		picked, e = pick(ctx, r, opt.MaxBytes)
		if e != nil {
			return empty, e
		}
		if opt.Offset != 0 || len(picked) == 0 || len(picked) != opt.Limit {
			return empty, c.ErrCorrupt
		}
		left := opt.MaxBytes
		for i, buf := range picked {
			if i < 0 || i >= len(r.Receipts) {
				return empty, c.ErrCorrupt
			}
			n := r.Receipts[i].Logical.Length
			if n > left || buf != nil && int64(len(buf)) != n {
				return empty, c.ErrCorrupt
			}
			left -= n
		}
	}
	if total == 0 {
		result.Status = "no_receipts"
		return result, nil
	}
	root, e := source.OpenRoot(q.Output, p.OutputObject)
	if e != nil {
		return empty, e
	}
	defer root.Close()
	folder := job.Folder(p.ID)
	dir, e := source.Subdir(root, folder, false)
	if e != nil {
		return empty, e
	}
	defer dir.Close()
	opened, e := dir.Stat(".")
	if e != nil {
		return empty, e
	}
	if opt.Details && opt.Limit == 0 {
		opt.Limit = MaxDetails
	}
	buf := make([]byte, 128<<10)
	index := -1
scan:
	for _, group := range list {
		for _, rec := range group.items {
			index++
			if picked != nil && result.Checked == opt.Limit {
				break scan
			}
			capture, chosen := picked[index]
			if index < opt.Offset || picked != nil && !chosen {
				continue
			}
			n := rec.Logical.Length
			if opt.Limit > 0 && result.Checked >= opt.Limit {
				result.Stop = "page"
			} else if opt.MaxBytes > 0 && n > opt.MaxBytes-result.CheckedBytes {
				result.Stop = "budget"
			}
			if result.Stop != "" {
				next := index
				result.Next = &next
				result.NextBytes = n
				break scan
			}
			kind := group.kind
			if kind == "ordinary" {
				switch {
				case rec.LimitedFrom > 0:
					kind = "limited"
				case rec.AssumedZero > 0:
					kind = "hypothesis"
				case strings.HasSuffix(rec.File, ".part"):
					kind = "fragment"
				}
			}
			state, read, err := examine(ctx, dir, rec, buf, capture)
			if err != nil {
				return empty, err
			}
			row := Entry{Index: index, Kind: kind, CandidateID: rec.CandidateID, File: rec.File, Logical: rec.Logical, Status: state, ReadBytes: read}
			result.ByKind[kind]++
			result.Checked++
			result.CheckedBytes += n
			result.ReadBytes += read
			if opt.Details {
				result.Items = append(result.Items, row)
			}
			if state == "matched" {
				result.Matched++
				result.MatchedBytes += n
			} else {
				result.Issues[state]++
				if !opt.Details {
					if len(result.Examples) < MaxExamples {
						result.Examples = append(result.Examples, row)
					} else {
						result.OmittedIssues++
					}
				}
			}
		}
	}
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	// Recheck root and directory names after the pass, not just the
	// still-open handles. Never silently switch to replacement paths.
	visible, e := source.OpenRoot(q.Output, p.OutputObject)
	if e != nil {
		return empty, e
	}
	defer visible.Close()
	there, e := visible.Lstat(folder)
	if e != nil || !there.IsDir() || !os.SameFile(opened, there) {
		return empty, c.ErrIdentity
	}
	switch {
	case result.Matched != result.Checked:
		result.Status = "differences"
	case result.Stop == "budget":
		result.Status = "budget_exhausted"
	case result.Matched == result.Total:
		result.Status = "verified"
		result.AllVerified = true
	default:
		result.Status = "page_verified"
	}
	return result, nil
}
