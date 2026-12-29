package dre

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/layout/md"
	"github.com/zorrozou/dre/internal/policy"
)

// ComposeMD returns a proposed storage manifest, never a grant. It reads
// only a completed MD inventory in the workspace of p. A new Plan
// binds the actual sources and Run rechecks the selected MD superblocks.
func ComposeMD(ctx context.Context, p PlanSpec, arrays ...string) (Storage, error) {
	return composeArrays(ctx, p, arrays, nil)
}

// ComposeMDMissing proposes a single clean but incomplete MD array.
// The caller must confirm all absent zero-based slots. It never removes
// a supplied disk or changes ComposeMD's complete-array requirement.
func ComposeMDMissing(ctx context.Context, p PlanSpec, array string, missing ...int) (Storage, error) {
	if len(missing) == 0 || len(missing) >= 256 {
		return Storage{}, ErrGrant
	}
	slots := slices.Clone(missing)
	slices.Sort(slots)
	return composeArrays(ctx, p, []string{array}, slots)
}

func composeArrays(ctx context.Context, p PlanSpec, arrays []string, missing []int) (Storage, error) {
	if err := ctx.Err(); err != nil {
		return Storage{}, err
	}
	q := p.Request
	if len(arrays) == 0 || len(arrays) > 256 {
		return Storage{}, ErrGrant
	}
	names := slices.Clone(arrays)
	slices.Sort(names)
	for i, array := range names {
		if array == "" || md.ValidateOptions(MDOptions{Array: array}) != nil || i > 0 && array == names[i-1] {
			return Storage{}, ErrGrant
		}
	}
	st, err := readMDInspection(ctx, p)
	if err != nil {
		return Storage{}, err
	}
	var out Storage
	used := map[string]bool{}
	for i, array := range names {
		group, err := composeMD(q, *st.Report.MD, array, missing)
		if err != nil {
			return Storage{}, err
		}
		for _, m := range group.Members {
			if used[m.ID] {
				return Storage{}, ErrGrant
			}
			used[m.ID] = true
		}
		out.Members = append(out.Members, group.Members...)
		out.Views = append(out.Views, group.Views...)
		if i == 0 {
			out.Target = group.Target
		} else {
			out.Attachments = append(out.Attachments, Binding{ID: fmt.Sprintf("component-%03d", i), Role: "component", View: group.Target})
		}
	}
	return out, nil
}

// Only a flat members manifest is eligible. In particular a narrower
// target read, a top-level gap, or a known missing member must not silently
// turn into a larger read on the next plan.
func composeMD(q Request, inv MDInventory, array string, missing []int) (Storage, error) {
	g := q.Storage
	if g == nil || len(g.Views) != 0 || len(q.Gaps) != 0 || q.Read.Offset != 0 || len(g.Members) == 0 || len(g.Members) > 256 {
		return Storage{}, ErrGrant
	}
	parents := map[string]MemberSpec{}
	for _, m := range g.Members {
		if !m.Read.Valid() || m.MissingBytes != 0 || m.ID == "" || parents[m.ID].ID != "" {
			return Storage{}, ErrGrant
		}
		parents[m.ID] = m
	}
	if parents[g.Target].Read.Length != q.Read.Length || !q.Read.Valid() {
		return Storage{}, ErrGrant
	}
	// Each input must resolve to a unique authorized member or complete
	// partition. Never synthesize a partition offset for a direct member.
	type source struct {
		parent string
		span   Span
	}
	ready := map[string]source{}
	if !q.MemberPartitions {
		if len(inv.Disks) != 0 || len(g.Members) != len(inv.Inputs) {
			return Storage{}, ErrGrant
		}
		// A direct member already names the authorized read view. Another
		// slice would apply its physical offset twice.
		for id, m := range parents {
			ready[id] = source{id, Span{Length: m.Read.Length}}
		}
	} else {
		if len(g.Members) != len(inv.Disks) {
			return Storage{}, ErrGrant
		}
		for _, disk := range inv.Disks {
			if disk.Status != "consistent" || disk.Size != parents[disk.ID].Read.Length {
				continue
			}
			for _, p := range disk.Partitions {
				if p.Input == "" || p.PossibleClone || !(Span{Length: disk.Size}).Contains(p.Span) {
					continue
				}
				if _, ok := ready[p.Input]; ok {
					return Storage{}, ErrCorrupt
				}
				ready[p.Input] = source{disk.ID, p.Span}
			}
		}
	}
	var set *MDArray
	for i := range inv.Arrays {
		if inv.Arrays[i].Array != array {
			continue
		}
		if set != nil {
			return Storage{}, ErrGrant
		}
		set = &inv.Arrays[i]
	}
	if set == nil || !set.Clean || len(set.Members) == 0 || len(set.Members) > 256 || len(set.Excluded) != 0 || len(set.Issues) != 0 {
		return Storage{}, ErrGrant
	}
	target := "md-" + array
	if parents[target].ID != "" {
		return Storage{}, ErrGrant
	}
	out := Storage{Target: target}
	selected := map[string]bool{}
	used := map[string]bool{}
	var ids []string
	for _, id := range set.Members {
		if id == "" {
			continue
		}
		ids = append(ids, id)
		x, ok := ready[id]
		if !ok || used[x.parent] || selected[id] || target == x.parent || q.MemberPartitions && parents[id].ID != "" || id == target {
			return Storage{}, ErrGrant
		}
		selected[id], used[x.parent] = true, true
		m := parents[x.parent]
		m.Gaps = slices.Clone(m.Gaps)
		out.Members = append(out.Members, m)
		if q.MemberPartitions {
			out.Views = append(out.Views, LayerSpec{ID: id, Kind: "slice", Inputs: []string{x.parent}, Offset: x.span.Offset, Length: x.span.Length})
		}
	}
	var inputs []MDInput
	for _, m := range inv.Inputs {
		if !selected[m.ID] {
			continue
		}
		if m.Status != "identified" || m.Size != ready[m.ID].span.Length {
			return Storage{}, ErrGrant
		}
		inputs = append(inputs, m)
	}
	if len(inputs) != len(selected) {
		return Storage{}, ErrCorrupt
	}
	// Do not silently turn an unreadable supplied member into an absent
	// slot. This opt-in path requires one unambiguous array on independent
	// parents, with no unused probe or physical member.
	if len(missing) > 0 && (len(inv.Arrays) != 1 || len(inv.Inputs) != len(inputs) || len(used) != len(parents)) {
		return Storage{}, ErrGrant
	}
	opt, n, err := md.Proposal(*set, inputs, missing...)
	if err != nil {
		return Storage{}, err
	}
	out.Views = append(out.Views, LayerSpec{ID: target, Kind: "md", Inputs: ids, Length: n, MD: &opt})
	return out, nil
}

// The inspection uses its own target range plus each companion's view.
// Never substitute the full underlying devices for these observed sizes.
func inspectionSizes(p PlanSpec) map[string]int64 {
	q := p.Request
	expected := map[string]int64{}
	if q.Storage == nil {
		expected[p.Origin.ID] = q.Read.Length
	} else {
		sizes := map[string]int64{}
		for _, v := range p.Views {
			sizes[v.ID] = v.Read.Length
		}
		expected[q.Storage.Target] = q.Read.Length
		for _, port := range q.Storage.Attachments {
			expected[port.View] = sizes[port.View]
		}
	}

	return expected
}

func readMDInspection(ctx context.Context, p PlanSpec) (*job.State, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q := p.Request
	if !q.InspectMD || !policy.BoundPlan(p, Grant{PlanID: p.ID}) {
		return nil, ErrGrant
	}
	st, err := engine.ReadSnapshot(q.Work, p.ID, nil)
	if err != nil {
		return nil, err
	}
	r := st.Report
	if !policy.BoundPlan(st.Plan, Grant{PlanID: p.ID}) || st.Phase != "done" || st.Plan.ID != p.ID || r.Summary.JobID != p.ID || r.MD == nil ||
		r.LVM != nil || r.Layout != nil || len(r.Candidates) != 0 || len(r.Receipts) != 0 || r.Summary.MDArrays != len(r.MD.Arrays) || r.Summary.LVMVersions != 0 ||
		st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Batch != nil ||
		r.Inodes != nil || r.Directories != nil || r.Allocation != nil || r.RawFragments != nil || len(r.Filesystems) != 0 || len(r.Volumes) != 0 ||
		r.Summary.Candidates != 0 || r.Summary.Delivered != 0 || r.Summary.Written != 0 || r.Summary.Scanned != 0 ||
		(r.Summary.Status != "completed" && r.Summary.Status != "partial") || (r.Summary.Status == "completed") != (r.MD.Status == "consistent") ||
		q.MemberPartitions != (len(r.MD.Disks) > 0) {
		return nil, ErrCorrupt
	}
	b, err := json.Marshal(r.MD)
	sum := sha256.Sum256(b)
	if err != nil || hex.EncodeToString(sum[:]) != st.Digest {
		return nil, ErrCorrupt
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if !q.MemberPartitions {
		expected := inspectionSizes(p)
		if !md.ValidDirectReport(r.MD, expected) {
			return nil, ErrCorrupt
		}
	}
	return st, nil
}
