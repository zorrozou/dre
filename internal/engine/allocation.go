package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"

	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Allocation reads only relevant tables. Any explicit member checks have run first.
// Resume repeats the query under the same source identities and budget.
func inspectAllocation(ctx context.Context, reg driver.Registry, st *job.State, v content.View, resume bool, layoutID string) (string, error) {
	q := st.Plan.Request
	_, fs, e := reg.Resolve(q.Drivers)
	if e != nil {
		return "", e
	}
	if len(fs) != 1 || len(st.Plan.Filesystems) != 1 || fs[0].Spec != st.Plan.Filesystems[0] {
		return "", c.ErrIdentity
	}
	if len(q.Methods) > 0 {
		names, err := driver.SelectMethods(fs, q.Methods)
		if err != nil || len(names) != 1 || !reflect.DeepEqual(names, q.Methods) || q.AllocationHistory || q.PriorFile != nil {
			return "", c.ErrIdentity
		}
	}
	provider, ok := u.ForInspection(fs[0].Driver, len(q.Methods) > 0)
	if !ok {
		return "", c.ErrIdentity
	}
	vol, e := catalog.Volume(v)
	if e != nil {
		return "", e
	}
	var report u.Report
	query := u.Query{Member: q.AllocationMember, Span: q.InspectAllocation}
	limit := min(q.Budget.Candidates, 8192)
	if q.AllocationBins > 0 {
		if q.AllocationHistory || q.PriorFile != nil {
			return "", c.ErrGrant
		}
		report, e = u.InspectBins(ctx, provider, vol, query, q.AllocationBins, limit)
	} else if q.PriorFile != nil {
		report, e = u.InspectPrior(ctx, provider, vol, query, *q.PriorFile, limit)
	} else {
		report, e = u.Inspect(ctx, provider, vol, query, q.AllocationHistory, limit)
	}
	if e != nil {
		return "", e
	}
	if report.Driver != fs[0].Spec || resume && !reflect.DeepEqual(st.Report.Allocation, &report) {
		return "", c.ErrIdentity
	}
	sum, e := allocationDigest(layoutID, report)
	if e != nil {
		return "", e
	}
	st.Report.Allocation = &report
	return sum, nil
}
func allocationDigest(layoutID string, report u.Report) (string, error) {
	b, e := json.Marshal(report)
	if e != nil {
		return "", e
	}
	if len(b) > 10<<20 {
		return "", c.ErrBudget
	}
	h := sha256.New()
	h.Write([]byte(layoutID))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (x *run) finishAllocation() error {
	st := x.state
	r := &st.Report
	if (r.Allocation == nil) != layoutReportOnly(st) || r.MD != nil || r.LVM != nil || len(r.Filesystems) > 0 || len(r.Volumes) > 0 || len(r.Candidates) > 0 || len(r.Receipts) > 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Phase != "scan" && st.Phase != "done" {
		return c.ErrCorrupt
	}
	if e := x.ctx.Err(); e != nil {
		return e
	}
	if e := x.file.Check(); e != nil {
		return e
	}
	st.Phase = "done"
	r.Summary.Status = "completed"
	if r.Allocation == nil || r.Allocation.Status != "completed" || r.Layout != nil && r.Layout.Status != "consistent" {
		r.Summary.Status = "partial"
	}
	return x.save("done")
}
