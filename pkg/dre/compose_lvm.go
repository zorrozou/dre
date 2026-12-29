package dre

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/layout/lvm2"
	"github.com/zorrozou/dre/internal/policy"
)

// ComposeLVM returns an unapproved manifest for one logical volume, chosen
// by exact committed VG text digest and LV name. It reads the inspection
// job, never the source media. Plan and Run must still check the graph.
func ComposeLVM(ctx context.Context, p PlanSpec, vgDigest, lv string) (Storage, error) {
	st, err := readLVInspection(ctx, p)
	if err != nil {
		return Storage{}, err
	}
	r := st.Report
	o, n, ids, err := lvm2.Proposal(*r.LVM, vgDigest, lv)
	if err != nil {
		return Storage{}, err
	}
	return extendLVM(ctx, &st.Plan, *r.LVM, LayerSpec{ID: "logical", Kind: "lvm2", Length: n, LVM: &o, Inputs: ids})
}

// Resolve only the dependencies of the selected PVs. st.Plan came from
// the snapshot, so returned slices do not reference caller-owned memory.
func extendLVM(ctx context.Context, p *PlanSpec, inv LVMInventory, lv LayerSpec) (Storage, error) {
	q := p.Request
	g := q.Storage
	sizes := map[string]int64{}
	if g == nil {
		src := MemberSpec{ID: p.Origin.ID, Path: q.Source, Device: q.Device, Read: q.Read, Gaps: q.Gaps}
		g = &Storage{Target: src.ID, Members: []MemberSpec{src}}
		sizes[g.Target] = q.Read.Length
	} else {
		for _, d := range p.Views {
			sizes[d.ID] = d.Read.Length
		}
		if q.Read.Offset != 0 || q.Read.Length != sizes[g.Target] || len(q.Gaps) != 0 {
			return Storage{}, ErrGrant
		}
	}
	eligible := map[string]bool{g.Target: true}
	for _, a := range g.Attachments {
		eligible[a.View] = true
	}
	all := slices.Clone(g.Views)
	if q.MemberPartitions {
		next := map[string]bool{}
		for _, disk := range inv.Disks {
			if disk.Status != "consistent" || !eligible[disk.ID] || sizes[disk.ID] != disk.Size {
				continue
			}
			for _, part := range disk.Partitions {
				if part.Input == "" || part.PossibleClone {
					continue
				}
				if _, ok := sizes[part.Input]; ok {
					return Storage{}, ErrGrant
				}
				next[part.Input] = true
				sizes[part.Input] = part.Span.Length
				all = append(all, LayerSpec{ID: part.Input, Kind: "slice", Inputs: []string{disk.ID}, Offset: part.Span.Offset, Length: part.Span.Length})
			}
		}
		eligible = next
	}
	if _, ok := sizes[lv.ID]; ok {
		return Storage{}, ErrGrant
	}
	observed := map[string]int64{}
	for _, x := range inv.Inputs {
		observed[x.ID] = x.Size
	}
	need := map[string]bool{}
	for _, id := range lv.Inputs {
		if !eligible[id] || sizes[id] <= 0 || sizes[id] != observed[id] {
			return Storage{}, ErrCorrupt
		}
		need[id] = true
	}
	out := Storage{Target: lv.ID}
	// The normalized plan is in dependency order. Preserve every binding
	// and relative offset on the way to a required member.
	for i := len(all) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return Storage{}, err
		}
		layer := all[i]
		if !need[layer.ID] {
			continue
		}
		switch layer.Kind {
		case "md":
			if layer.Length <= 0 || layer.MD == nil || layer.MD.InputsSHA256 == "" {
				return Storage{}, ErrGrant
			}
		case "slice", "stripe", "linear":
		default:
			return Storage{}, ErrGrant
		}
		delete(need, layer.ID)
		out.Views = append(out.Views, layer)
		for _, id := range layer.Inputs {
			need[id] = true
		}
	}
	slices.Reverse(out.Views)
	for _, m := range g.Members {
		if !need[m.ID] {
			continue
		}
		if m.MissingBytes != 0 || !m.Read.Valid() {
			return Storage{}, ErrGrant
		}
		delete(need, m.ID)
		out.Members = append(out.Members, m)
	}
	if len(need) != 0 || len(out.Members) == 0 || len(out.Views) >= 1024 {
		return Storage{}, ErrGrant
	}
	out.Views = append(out.Views, lv)
	return out, nil
}

// readLVInspection opens the existing report only, never the input media.
func readLVInspection(ctx context.Context, p PlanSpec) (*job.State, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q := p.Request
	if !q.InspectLVM || q.LVMHistory || q.LVMBackup != "" || !policy.BoundPlan(p, Grant{PlanID: p.ID}) {
		return nil, ErrGrant
	}
	st, err := engine.ReadSnapshot(q.Work, p.ID, nil)
	if err != nil {
		return nil, err
	}
	r := st.Report
	if !policy.BoundPlan(st.Plan, Grant{PlanID: p.ID}) || st.Phase != "done" || st.Plan.ID != p.ID || r.Summary.JobID != p.ID || r.LVM == nil ||
		r.MD != nil || r.Layout != nil || len(r.Candidates) != 0 || len(r.Receipts) != 0 || r.Summary.LVMVersions != len(r.LVM.Groups) ||
		(r.Summary.Status != "completed" && r.Summary.Status != "partial") || (r.Summary.Status == "completed") != (r.LVM.Status == "consistent") ||
		q.MemberPartitions != (len(r.LVM.Disks) > 0) {
		return nil, ErrCorrupt
	}
	b, err := json.Marshal(r.LVM)
	sum := sha256.Sum256(b)
	if err != nil || hex.EncodeToString(sum[:]) != st.Digest {
		return nil, ErrCorrupt
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if !q.MemberPartitions {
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
		if !lvm2.ValidDirectReport(r.LVM, expected) {
			return nil, ErrCorrupt
		}
	}
	return st, nil
}
