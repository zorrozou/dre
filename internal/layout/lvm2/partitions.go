package lvm2

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/partition"
)

// InspectPartitions only passes complete partition slices to the ordinary PV
// scanner. An explicitly named backup is a separate text input, never a disk.
func InspectPartitions(ctx context.Context, inputs map[string]content.View, sector int64, opts c.LVMInspectOptions) (c.LVMInventory, error) {
	var inv c.LVMInventory
	if len(inputs) < 1 || len(inputs) > 256 || opts.Backup != "" && (inputs[opts.Backup] == nil || len(inputs) < 2) {
		return inv, c.ErrRange
	}
	disks := maps.Clone(inputs)
	if opts.Backup != "" {
		delete(disks, opts.Backup)
	}
	rows, views, err := partition.Discover(ctx, disks, sector)
	if err != nil {
		return inv, err
	}
	if opts.Backup != "" {
		if _, ok := views[opts.Backup]; ok {
			return inv, c.ErrGrant
		}
		views[opts.Backup] = inputs[opts.Backup]
	}
	if len(views) == 0 {
		inv.Status = "unrecognized"
		inv.Inputs = []c.LVMInput{}
	} else {
		inv, err = Inspect(ctx, views, opts)
		if err != nil {
			return c.LVMInventory{}, err
		}
	}
	inv.Disks = rows
	restrictPartitions(&inv)
	if b, e := json.Marshal(inv); e != nil || len(b) > maxObservation {
		return c.LVMInventory{}, c.ErrBudget
	}
	return inv, nil
}

// Several independent PVs can legitimately be partitions of the same disk.
// Preserve their addresses but flag that they share a parent. Repeated GPT
// identities, in contrast, must not silently bind apparently distinct PVs.
func restrictPartitions(inv *c.LVMInventory) {
	clone := map[string]bool{}
	parents := map[string]string{}
	for _, d := range inv.Disks {
		if inv.Status == "consistent" && (d.Status != "consistent" || len(d.Partitions) == 0) {
			inv.Status = "partial"
		}
		for _, part := range d.Partitions {
			if part.Input != "" {
				parents[part.Input] = d.ID
				clone[part.Input] = part.PossibleClone
			}
		}
	}
	for i := range inv.Groups {
		g := &inv.Groups[i]
		used := map[string]bool{}
		for j := range g.PVs {
			p := &g.PVs[j]
			if p.Input == "" {
				continue
			}
			if clone[p.Input] {
				p.Input = ""
				p.Reason = "repeated GPT disk or partition identity"
				if len(g.Committed) > 0 {
					g.Status = "ambiguous"
				}
				inv.Status = "partial"
				continue
			}
			id := parents[p.Input]
			if used[id] {
				reason(&g.Issues, "physical volumes share one parent input")
				if g.Status == "consistent" {
					g.Status = "degraded"
				}
				inv.Status = "partial"
			}
			used[id] = true
		}
	}
}
