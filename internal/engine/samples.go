package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/export"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/safefs"
)

// inspection is transient. Never persist either the requested bytes or
// their base64 representation in a job, including on a failed batch.
type inspection struct {
	snapshot string
	ranges   []c.SampleRange
	size     int64
	prior    int64
	result   c.SampleResponse
}

func ReadSamples(reg driver.Registry, ctx context.Context, p c.PlanSpec, g c.Grant, snapshot string, items []c.SampleRange) (c.SampleResponse, error) {
	var empty c.SampleResponse
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if !p.Request.ReportOnly || p.Request.PreviewBudget <= 0 || g.PlanID == "" || p.ID != g.PlanID || !job.ValidID(snapshot) {
		return empty, c.ErrGrant
	}
	if len(items) == 0 || len(items) > c.MaxSampleRanges {
		return empty, c.ErrRange
	}
	t := &inspection{snapshot: snapshot, ranges: slices.Clone(items)}
	for _, item := range t.ranges {
		if !safefs.Name(item.CandidateID) || !item.Logical.Valid() {
			return empty, c.ErrRange
		}
		if item.Logical.Length > c.MaxSampleBytes-t.size {
			return empty, c.ErrBudget
		}
		t.size += item.Logical.Length
	}
	if _, e := executeJob(reg, ctx, p, g, true, nil, t); e != nil {
		return empty, e
	}
	if len(t.result.Samples) != len(t.ranges) {
		return empty, c.ErrCorrupt
	}
	return t.result, nil
}

// Before source reads check the reviewed snapshot, remaining allowance,
// and logical eligibility. export.Parts subsequently reconstructs and
// validates the actual views and delivery selection from the input.
func (t *inspection) bind(st *job.State, seal string) error {
	q, r := st.Plan.Request, &st.Report
	s := &r.Summary
	if seal != t.snapshot {
		return c.ErrIdentity
	}
	if st.Phase != "done" || !q.ReportOnly || !st.ValidPreviewState() || s.Preview == nil || s.PreviewUsage == nil || s.Status != "completed" && s.Status != "partial" {
		return c.ErrGrant
	}
	if t.size > s.PreviewUsage.Limit-s.PreviewUsage.Used {
		return c.ErrBudget
	}
	if e := verifySelection(st.Plan, r); e != nil {
		return e
	}
	candidates := make(map[string]*c.Candidate, len(r.Candidates))
	for i := range r.Candidates {
		a := &r.Candidates[i]
		if candidates[a.ID] != nil {
			return c.ErrCorrupt
		}
		candidates[a.ID] = a
	}
	var capped job.CopyPlan
	if q.CopyToLimit {
		p, e := job.BuildCopyPlan(q, r.Candidates)
		if e != nil {
			return e
		}
		capped = p
	}
	for _, v := range t.ranges {
		a := candidates[v.CandidateID]
		if a == nil || a.NestedReportOnly || a.Correlation != nil && a.Correlation.DeliverVia != "" && a.Correlation.DeliverVia != a.ID ||
			a.AssumedZero != 0 || a.HypothesisSHA256 != "" || !q.Selects(*a) || !catalog.ValidPrefix(q.CarveFilter, a) || !catalog.Eligible(q.CarveFilter, a) ||
			a.File != nil && (!catalog.Allowed(q, *a.File) || catalog.HasAssumedZero(*a.File)) {
			return c.ErrGrant
		}
		switch a.Disposition {
		case "mapped", "complete":
			if !(c.Span{Length: a.Region.Length}).Contains(v.Logical) {
				return c.ErrRange
			}
		case "fragments":
			if !q.AllowPartial {
				return c.ErrGrant
			}
			var base int64
			if a.File != nil && a.File.Fragment != nil {
				base = a.File.Fragment.Offset
			}
			spans, e := catalog.FragmentRanges(a, base, q.JoinFragments)
			if e != nil {
				return e
			}
			if !slices.ContainsFunc(spans, func(w c.Span) bool { return w.Contains(v.Logical) }) {
				return c.ErrRange
			}
		default:
			return c.ErrGrant
		}
		if q.CopyToLimit && !slices.ContainsFunc(capped.Units, func(u job.CopyUnit) bool { return u.ID == a.ID && u.Logical.Contains(v.Logical) }) {
			return c.ErrGrant
		}
	}
	t.prior = s.ReadBytes
	return nil
}

// All of the samples must be within ordinary units. A raw artifact,
// a zero assumption or a derived trim cannot extend an authorization.
func (t *inspection) read(x *run, parts []export.Part) error {
	st := x.state
	r := &st.Report
	if st.Phase != "done" || t.result.JobID != "" || r.Summary.PreviewUsage == nil {
		return c.ErrCorrupt
	}
	chosen := make([]*export.Part, len(t.ranges))
	props := make(map[string]*c.Candidate, len(r.Candidates))
	for i := range r.Candidates {
		a := &r.Candidates[i]
		props[a.ID] = a
	}
	for i, v := range t.ranges {
		for j := range parts {
			p := &parts[j]
			if p.ID != v.CandidateID || !p.Logical.Contains(v.Logical) {
				continue
			}
			if chosen[i] != nil || p.AssumedZero != 0 || props[p.ID] == nil {
				return c.ErrCorrupt
			}
			chosen[i] = p
		}
		if chosen[i] == nil {
			return c.ErrGrant
		}
	}
	result := c.SampleResponse{JobID: st.Plan.ID, FromSnapshot: t.snapshot}
	for i, p := range chosen {
		a, e := p.ReadSample(x.ctx, t.ranges[i].Logical)
		if e != nil {
			return e
		}
		src := props[p.ID]
		a.Driver = src.Driver
		a.CandidateGrade = src.Grade
		a.Disposition = src.Disposition
		if p.LimitedFrom > 0 {
			a.Disposition = "fragments"
		}
		result.Samples = append(result.Samples, a)
	}
	use := r.Summary.PreviewUsage
	if t.size > use.Limit-use.Used {
		return c.ErrBudget
	}
	use.Used += t.size
	use.Calls++
	result.Usage = *use
	result.ReadBytes = x.meter.ReadBytes()
	t.result = result
	return nil
}

// On a failed attempt keep the completed report and charge any source
// reads, but no released bytes. The job lock is held until this returns.
func (t *inspection) recordFailure(s *job.Store, id string, n int64, err error) error {
	if n == 0 {
		return err
	}
	var seal string
	st, e := s.LoadWithDigest(id, &seal)
	if e != nil {
		return errors.Join(err, e)
	}
	if seal != t.snapshot || st.Report.Summary.ReadBytes != t.prior {
		return errors.Join(err, c.ErrIdentity)
	}
	st.Report.Summary.ReadBytes += n
	return errors.Join(err, s.Save(st))
}
