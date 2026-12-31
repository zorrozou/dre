package dre

import (
	"context"
	"sort"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
)

// AllocationBriefQuery optionally pins the saved checkpoint and includes
// up to Limit bins containing the most confirmed free bytes (maximum 16).
// The zero value requests totals only.
type AllocationBriefQuery struct {
	Snapshot string `json:"snapshot,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// AllocationBrief is a historical observation, never a list of extents
// safe to carve. MostFree rows can include used and unknown space.
type AllocationBrief struct {
	JobID            string `json:"job_id"`
	Snapshot         string `json:"snapshot"`
	Status           string `json:"status"`
	AllocationStatus string `json:"allocation_status"`
	CheckedNow       bool   `json:"checked_now"`
	Driver           string `json:"driver"`
	DriverVersion    string `json:"driver_version"`
	Method           string `json:"method,omitempty"`
	Partition        int    `json:"partition,omitempty"`
	Member           string `json:"member"`
	Span
	Free        int64           `json:"free_bytes"`
	Occupied    int64           `json:"occupied_bytes"`
	Unknown     int64           `json:"unknown_bytes"`
	Conflict    int64           `json:"conflict_bytes"`
	FreeRuns    int             `json:"free_runs"`
	LargestFree *Span           `json:"largest_free,omitempty"`
	BinCount    int             `json:"bin_count"`
	MostFree    []AllocationBin `json:"most_free,omitempty"`
}

// QueryAllocationBrief reads a trusted job directory only. Neither the
// original source nor an output directory needs to exist. For detailed
// reports a single aggregate is derived, without inventing saved bins.
func QueryAllocationBrief(ctx context.Context, work, id string, q AllocationBriefQuery) (AllocationBrief, error) {
	var empty AllocationBrief
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if !job.ValidID(id) || q.Limit < 0 || q.Limit > 16 || q.Snapshot != "" && !job.ValidID(q.Snapshot) {
		return empty, ErrRange
	}
	var seal string
	st, err := engine.ReadSnapshot(work, id, &seal)
	if err != nil {
		return empty, err
	}
	if q.Snapshot != "" && q.Snapshot != seal {
		return empty, ErrIdentity
	}
	p, err := engine.AllocationSnapshot(ctx, st, id)
	if err != nil {
		return empty, err
	}
	a, r := st.Report.Allocation, st.Plan.Request
	out := AllocationBrief{JobID: id, Snapshot: seal, Status: st.Report.Summary.Status, AllocationStatus: a.Status,
		Driver: a.Driver.Name, DriverVersion: a.Driver.Version, Member: a.Member, Partition: r.Partition,
		Span: a.Span, Free: a.Free, Occupied: a.Occupied, Unknown: a.Unknown, Conflict: a.Conflict,
		FreeRuns: p.FreeRuns, LargestFree: p.LargestFree, BinCount: r.AllocationBins}
	if r.AllocationBins == 0 {
		b := p.Bins[0]
		out.Free, out.Occupied, out.Unknown, out.Conflict = b.Free, b.Occupied, b.Unknown, b.Conflict
	}
	if len(r.Methods) == 1 {
		out.Method = r.Methods[0]
	}
	if q.Limit > 0 {
		if out.BinCount == 0 {
			return empty, ErrRange
		}
		sort.SliceStable(p.Bins, func(i, j int) bool { return p.Bins[i].Free > p.Bins[j].Free })
		for _, b := range p.Bins {
			if len(out.MostFree) == q.Limit || b.Free == 0 {
				break
			}
			out.MostFree = append(out.MostFree, b)
		}
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	return out, nil
}
