package dre

import (
	"context"
	"fmt"
	"slices"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/layout/md"
	"github.com/zorrozou/dre/internal/policy"
)

// ComposeMD returns a proposed storage manifest, never a grant. It reads
// only a completed partition inventory in the workspace of p. A new Plan
// binds the actual sources and Run rechecks the selected MD superblocks.
func ComposeMD(ctx context.Context, p PlanSpec, arrays ...string) (Storage, error) {
	if err := ctx.Err(); err != nil {
		return Storage{}, err
	}
	q := p.Request
	if !q.InspectMD || !q.MemberPartitions || !policy.BoundPlan(p, Grant{PlanID: p.ID}) || len(arrays) == 0 || len(arrays) > 256 {
		return Storage{}, ErrGrant
	}
	names := slices.Clone(arrays)
	slices.Sort(names)
	for i, array := range names {
		if array == "" || md.ValidateOptions(MDOptions{Array: array}) != nil || i > 0 && array == names[i-1] {
			return Storage{}, ErrGrant
		}
	}
	st, err := engine.ReadSnapshot(q.Work, p.ID, nil)
	if err != nil {
		return Storage{}, err
	}
	if st.Phase != "done" || st.Plan.ID != p.ID || st.Report.MD == nil || st.Report.Summary.JobID != p.ID {
		return Storage{}, ErrCorrupt
	}
	if err := ctx.Err(); err != nil {
		return Storage{}, err
	}
	var out Storage
	used := map[string]bool{}
	for i, array := range names {
		group, err := composeMD(q, *st.Report.MD, array)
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
func composeMD(q Request, inv MDInventory, array string) (Storage, error) {
	g := q.Storage
	if g == nil || len(g.Views) != 0 || len(q.Gaps) != 0 || q.Read.Offset != 0 || len(g.Members) != len(inv.Disks) || len(g.Members) == 0 || len(g.Members) > 256 {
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
	// Only complete, uniquely attributed partitions may be selected. Other
	// arrays and unrecognized partitions cannot enter the proposed graph.
	type source struct {
		parent string
		part   MemberPartition
	}
	ready := map[string]source{}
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
			ready[p.Input] = source{disk.ID, p}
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
	if set == nil || set.Status != "consistent" || !set.Clean || len(set.Members) == 0 || len(set.Members) > 256 || len(set.Excluded) != 0 || len(set.Issues) != 0 {
		return Storage{}, ErrGrant
	}
	target := "md-" + array
	if parents[target].ID != "" {
		return Storage{}, ErrGrant
	}
	out := Storage{Target: target}
	selected := map[string]bool{}
	used := map[string]bool{}
	for _, id := range set.Members {
		x, ok := ready[id]
		if !ok || used[x.parent] || selected[id] || target == x.parent || parents[id].ID != "" || id == target {
			return Storage{}, ErrGrant
		}
		selected[id], used[x.parent] = true, true
		m := parents[x.parent]
		m.Gaps = slices.Clone(m.Gaps)
		out.Members = append(out.Members, m)
		out.Views = append(out.Views, LayerSpec{ID: id, Kind: "slice", Inputs: []string{x.parent}, Offset: x.part.Span.Offset, Length: x.part.Span.Length})
	}
	var inputs []MDInput
	for _, m := range inv.Inputs {
		if !selected[m.ID] {
			continue
		}
		if m.Status != "identified" || m.Size != ready[m.ID].part.Span.Length {
			return Storage{}, ErrGrant
		}
		inputs = append(inputs, m)
	}
	if len(inputs) != len(selected) {
		return Storage{}, ErrCorrupt
	}
	opt, n, err := md.Proposal(*set, inputs)
	if err != nil {
		return Storage{}, err
	}
	out.Views = append(out.Views, LayerSpec{ID: target, Kind: "md", Inputs: slices.Clone(set.Members), Length: n, MD: &opt})
	return out, nil
}
