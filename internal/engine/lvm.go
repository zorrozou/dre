package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/layout/graph"
	"github.com/zorrozou/dre/internal/layout/lvm2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func inspectLVM(ctx context.Context, st *job.State, v content.View, resume bool) (string, error) {
	id := st.Plan.Origin.ID
	if g := st.Plan.Request.Storage; g != nil {
		id = g.Target
	}
	primary, err := f.Slice(v, id, v.Descriptor().Read)
	if err != nil {
		return "", err
	}
	inputs := map[string]content.View{id: primary}
	for _, m := range graph.Companions(v) {
		if _, ok := inputs[m.View]; ok {
			return "", c.ErrGrant
		}
		inputs[m.View] = m.Input
	}
	q := st.Plan.Request
	opts := c.LVMInspectOptions{History: q.LVMHistory, Backup: q.LVMBackup}
	var inv c.LVMInventory
	if q.MemberPartitions {
		inv, err = lvm2.InspectPartitions(ctx, inputs, q.SectorSize, opts)
	} else {
		inv, err = lvm2.Inspect(ctx, inputs, opts)
	}
	if err != nil {
		return "", err
	}
	if resume && !reflect.DeepEqual(&inv, st.Report.LVM) {
		return "", c.ErrIdentity
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	st.Report.LVM = &inv
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

func (x *run) finishLVM() error {
	st := x.state
	if st.Report.LVM == nil || st.Report.MD != nil || st.Report.Layout != nil || len(st.Report.Candidates) > 0 || len(st.Report.Receipts) > 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Phase != "scan" && st.Phase != "done" {
		return c.ErrCorrupt
	}
	if e := x.ctx.Err(); e != nil {
		return e
	}
	if e := x.file.Check(); e != nil {
		return e
	}
	st.Phase = "done"
	st.Report.Summary.Status = "completed"
	st.Report.Summary.LVMVersions = len(st.Report.LVM.Groups)
	if st.Report.LVM.Status != "consistent" {
		st.Report.Summary.Status = "partial"
	}
	return x.save("done")
}

// Version the primary dependency chain, not unrelated attachment snapshots.
// Filesystem-level roots and journal generations remain independent fields.
func storageInputs(q c.Request) map[string]bool {
	active := map[string]bool{q.Storage.Target: true}
	for i := len(q.Storage.Views) - 1; i >= 0; i-- {
		v := q.Storage.Views[i]
		if active[v.ID] {
			for _, p := range v.Inputs {
				active[p] = true
			}
		}
	}
	return active
}

// ActiveLVM excludes side inputs (for example a companion log) when
// reporting data ancestry. Require exactly the selected graph's layers.
func ActiveLVM(q c.Request, assemblies []c.LVMAssembly) ([]c.LVMAssembly, string, error) {
	if q.Storage == nil {
		if len(assemblies) > 0 {
			return nil, "", c.ErrCorrupt
		}
		return nil, "", nil
	}
	if len(assemblies) > 64 {
		return nil, "", c.ErrCorrupt
	}
	active := storageInputs(q)
	all := make(map[string]c.LayerSpec)
	required := 0
	for _, layer := range q.Storage.Views {
		if layer.Kind == "lvm2" {
			all[layer.ID] = layer
			if active[layer.ID] {
				required++
			}
		}
	}
	var selected []c.LVMAssembly
	for _, a := range assemblies {
		layer, ok := all[a.View]
		if !ok {
			return nil, "", c.ErrCorrupt
		}
		delete(all, a.View)
		if !active[a.View] {
			continue
		}
		if !lvm2.ValidAssembly(a, layer) {
			return nil, "", c.ErrCorrupt
		}
		selected = append(selected, a)
	}
	if len(selected) != required {
		return nil, "", c.ErrCorrupt
	}
	return selected, storageVersion(q, selected), nil
}

func storageVersion(q c.Request, assemblies []c.LVMAssembly) string {
	if q.Storage == nil || len(assemblies) == 0 {
		return ""
	}
	active := storageInputs(q)
	var ids []string
	for _, a := range assemblies {
		if active[a.View] {
			ids = append(ids, a.Version)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	if len(ids) == 1 {
		return ids[0]
	}
	b, _ := json.Marshal(ids)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
