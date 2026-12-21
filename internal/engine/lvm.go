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
	inv, err := lvm2.Inspect(ctx, inputs, c.LVMInspectOptions{History: st.Plan.Request.LVMHistory, Backup: st.Plan.Request.LVMBackup})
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
func storageVersion(q c.Request, assemblies []c.LVMAssembly) string {
	if q.Storage == nil || len(assemblies) == 0 {
		return ""
	}
	active := map[string]bool{q.Storage.Target: true}
	for i := len(q.Storage.Views) - 1; i >= 0; i-- {
		v := q.Storage.Views[i]
		if active[v.ID] {
			for _, p := range v.Inputs {
				active[p] = true
			}
		}
	}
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
