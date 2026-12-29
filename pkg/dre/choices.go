package dre

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/layout/lvm2"
)

// ChoiceQuery paginates selectable and manual rows in canonical inspection
// order. Use the plan and observation digest from the first page to continue.
type ChoiceQuery struct {
	Offset   int
	Limit    int
	Snapshot string
}

// StorageChoices describes saved evidence, not the current media.
// CanCompose means an individual manifest can be constructed. It gives
// no permission or guarantee about completeness of the recovered data.
type StorageChoices struct {
	Snapshot string        `json:"snapshot"`
	Status   string        `json:"status"`
	Mode     string        `json:"mode"`
	Total    int           `json:"total"`
	Offset   int           `json:"offset"`
	Next     int           `json:"next,omitempty"`
	Arrays   []ArrayChoice `json:"arrays,omitempty"`
	Groups   []GroupChoice `json:"groups,omitempty"`
}
type ArrayChoice struct {
	Array   string `json:"array"`
	Level   int    `json:"level"`
	Events  uint64 `json:"events"`
	Status  string `json:"status"`
	Clean   bool   `json:"clean"`
	Present int    `json:"present"`
	Slots   int    `json:"slots"`
	// MissingSlots is present only when an explicit ComposeMDMissing
	// request is eligible. CanCompose always describes default selection.
	MissingSlots []int `json:"missing_slots,omitempty"`
	Excluded     int   `json:"excluded,omitempty"`
	Issues       int   `json:"issues,omitempty"`
	Bytes        int64 `json:"bytes,omitempty"`
	CanCompose   bool  `json:"can_compose"`
}
type GroupChoice struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Sequence uint64         `json:"sequence"`
	Digest   string         `json:"digest"`
	Status   string         `json:"status"`
	Present  int            `json:"present"`
	PVs      int            `json:"pvs"`
	Issues   int            `json:"issues,omitempty"`
	Hidden   int            `json:"hidden,omitempty"`
	Volumes  []VolumeChoice `json:"volumes,omitempty"`
}
type VolumeChoice struct {
	Name       string `json:"name"`
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Origin     string `json:"origin,omitempty"`
	Bytes      int64  `json:"bytes,omitempty"`
	Issues     int    `json:"issues,omitempty"`
	CanCompose bool   `json:"can_compose"`
}

// ListStorageChoices reads a completed MD or plain LVM inspection
// from its workspace. No paths, user bytes or raw metadata are returned.
func ListStorageChoices(ctx context.Context, p PlanSpec, q ChoiceQuery) (StorageChoices, error) {
	var zero StorageChoices
	if e := ctx.Err(); e != nil {
		return zero, e
	}
	if q.Offset < 0 || q.Limit < 0 || q.Limit > 128 || q.Offset > 1<<21 ||
		q.Offset > 0 && q.Snapshot == "" || q.Snapshot != "" && !job.ValidID(q.Snapshot) {
		return zero, ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 16
	}
	var st *job.State
	var err error
	if p.Request.InspectLVM {
		st, err = readLVInspection(ctx, p)
	} else if p.Request.InspectMD {
		st, err = readMDInspection(ctx, p)
	} else {
		return zero, ErrGrant
	}
	if err != nil {
		return zero, err
	}
	if st.Plan.ID != p.ID || st.Phase != "done" {
		return zero, ErrCorrupt
	}
	// Equal metadata on two different plans must not join their pages.
	sum := sha256.Sum256([]byte("dre/choices/1:" + p.ID + ":" + st.Digest))
	snapshot := hex.EncodeToString(sum[:])
	if q.Snapshot != "" && snapshot != q.Snapshot {
		return zero, ErrIdentity
	}
	result := StorageChoices{Snapshot: snapshot, Offset: q.Offset}
	if p.Request.InspectMD {
		inv := st.Report.MD
		if inv == nil {
			return zero, ErrCorrupt
		}
		result.Mode, result.Status, result.Total = "md", inv.Status, len(inv.Arrays)
		for i := q.Offset; i < min(result.Total, q.Offset+q.Limit); i++ {
			if e := ctx.Err(); e != nil {
				return zero, e
			}
			a := inv.Arrays[i]
			x := ArrayChoice{Array: a.Array, Level: a.Level, Events: a.Events, Status: a.Status, Clean: a.Clean, Slots: len(a.Members), Excluded: len(a.Excluded), Issues: len(a.Issues)}
			var missing []int
			for slot, id := range a.Members {
				if id != "" {
					x.Present++
				} else {
					missing = append(missing, slot)
				}
			}
			if spec, e := composeMD(p.Request, *inv, a.Array, missing); e == nil {
				if len(missing) > 0 {
					x.MissingSlots = missing
				} else {
					x.CanCompose = true
					x.Bytes = spec.Views[len(spec.Views)-1].Length
				}
			}
			result.Arrays = append(result.Arrays, x)
		}
	} else if err := result.volumes(ctx, &st.Plan, *st.Report.LVM, q); err != nil {
		return zero, err
	}
	if q.Offset > result.Total {
		return zero, ErrRange
	}
	if q.Offset+q.Limit < result.Total {
		result.Next = q.Offset + q.Limit
	}
	return result, nil
}

func (r *StorageChoices) volumes(ctx context.Context, p *PlanSpec, inv LVMInventory, q ChoiceQuery) error {
	r.Mode, r.Status = "lvm2", inv.Status
	for _, g := range inv.Groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		stores := map[string]string{}
		for _, v := range g.LVs {
			for _, s := range v.Segments {
				if s.Kind == "snapshot" && s.Store != "" {
					stores[s.Store] = s.Origin
				}
			}
		}
		x := GroupChoice{ID: g.ID, Name: g.Name, Sequence: g.Sequence, Digest: g.Digest, Status: g.Status, PVs: len(g.PVs), Issues: len(g.Issues)}
		for _, pv := range g.PVs {
			if pv.Input != "" {
				x.Present++
			}
		}
		start := r.Total
		for _, v := range g.LVs {
			origin, snapshot := stores[v.Name]
			if !v.Visible && !snapshot {
				x.Hidden++
				continue
			}
			r.Total++
			if r.Total <= q.Offset || r.Total > q.Offset+q.Limit {
				continue
			}
			row := VolumeChoice{ID: v.ID, Name: v.Name, Kind: "other", Issues: len(v.Issues)}
			switch {
			case snapshot:
				row.Kind, row.Origin = "snapshot", origin
			case len(v.Segments) == 1 && v.Segments[0].Kind == "thin":
				seg := v.Segments[0]
				row.Kind = "thin"
				if seg.Origin != "" {
					row.Kind, row.Origin = "thin-snapshot", seg.Origin
				}
			case len(v.Segments) > 0:
				row.Kind = "linear"
				for _, s := range v.Segments {
					if s.Kind != "striped" {
						row.Kind = "other"
						break
					}
					if len(s.Columns) > 1 {
						row.Kind = "striped"
					}
				}
			}
			x.Volumes = append(x.Volumes, row)
		}
		// A group without a public volume remains visible as one manual row.
		if start == r.Total {
			r.Total++
		}
		if start >= q.Offset+q.Limit || r.Total <= q.Offset {
			continue
		}
		if len(x.Volumes) > 0 {
			group, err := lvm2.PrepareGroup(inv, g.Digest)
			if err == nil {
				bound := false
				for i := range x.Volumes {
					if err := ctx.Err(); err != nil {
						return err
					}
					row := &x.Volumes[i]
					opt, n, ids, err := group.Volume(row.Name)
					if err != nil {
						continue
					}
					if !bound {
						_, err = extendLVM(ctx, p, inv, LayerSpec{ID: "logical", Kind: "lvm2", Length: n, LVM: &opt, Inputs: ids})
						if err != nil {
							if ctx.Err() != nil {
								return ctx.Err()
							}
							break
						}
						bound = true
					}
					row.CanCompose, row.Bytes = true, n
				}
			}
		}
		r.Groups = append(r.Groups, x)
	}
	return ctx.Err()
}
