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
	"github.com/zorrozou/dre/internal/layout/md"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func inspectMD(ctx context.Context, st *job.State, v content.View, resume bool) (string, error) {
	id := st.Plan.Origin.ID
	if g := st.Plan.Request.Storage; g != nil {
		id = g.Target
	}
	primary, err := f.Slice(v, id, v.Descriptor().Read)
	if err != nil {
		return "", err
	}
	inputs := []md.Input{{ID: id, View: primary}}
	for _, m := range graph.Companions(v) {
		inputs = append(inputs, md.Input{ID: m.View, View: m.Input})
	}
	var inv c.MDInventory
	if st.Plan.Request.MemberPartitions {
		inv, err = md.InspectPartitions(ctx, inputs, st.Plan.Request.SectorSize)
	} else {
		inv, err = md.Inspect(ctx, inputs)
	}
	if err != nil {
		return "", err
	}
	if resume && !reflect.DeepEqual(&inv, st.Report.MD) {
		return "", c.ErrIdentity
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	st.Report.MD = &inv
	digest := sha256.Sum256(b)
	return hex.EncodeToString(digest[:]), nil
}

func (x *run) finishMD() error {
	st := x.state
	if st.Report.MD == nil || st.Report.Layout != nil || len(st.Report.Candidates) > 0 || len(st.Report.Receipts) > 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Phase != "scan" && st.Phase != "done" {
		return c.ErrCorrupt
	}
	if err := x.ctx.Err(); err != nil {
		return err
	}
	if err := x.file.Check(); err != nil {
		return err
	}
	st.Phase = "done"
	st.Report.Summary.Status = "completed"
	st.Report.Summary.MDArrays = len(st.Report.MD.Arrays)
	if st.Report.MD.Status != "consistent" {
		st.Report.Summary.Status = "partial"
	}
	return x.save("done")
}
