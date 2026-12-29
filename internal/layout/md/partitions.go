package md

import (
	"context"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/partition"
)

// InspectPartitions examines metadata only. It never passes inferred
// partition roles to Open, even for a consistent array.
func InspectPartitions(ctx context.Context, inputs []Input, sector int64) (c.MDInventory, error) {
	var inv c.MDInventory
	if len(inputs) < 1 || len(inputs) > maxSlots {
		return inv, c.ErrRange
	}
	parents := map[string]content.View{}
	for _, x := range inputs {
		if _, ok := parents[x.ID]; ok {
			return inv, c.ErrGrant
		}
		parents[x.ID] = x.View
	}
	disks, views, err := partition.Discover(ctx, parents, sector)
	if err != nil {
		return inv, err
	}
	if len(views) > 0 {
		parts := make([]Input, 0, len(views))
		for id, v := range views {
			parts = append(parts, Input{ID: id, View: v})
		}
		inv, err = Inspect(ctx, parts)
		if err != nil {
			return c.MDInventory{}, err
		}
	} else {
		inv.Status = "unrecognized"
		inv.Inputs = []c.MDInput{}
	}
	inv.Disks = disks
	restrictPartitions(&inv)
	return inv, nil
}

// Distinct partition numbers do not establish independent redundancy.
// Preserve the individual probes so an operator can review conflicts.
func restrictPartitions(inv *c.MDInventory) {
	origin := map[string]string{}
	clone := map[string]bool{}
	for _, d := range inv.Disks {
		if inv.Status == "consistent" && (d.Status != "consistent" || len(d.Partitions) == 0) {
			inv.Status = "partial"
		}
		for _, p := range d.Partitions {
			if p.Input != "" {
				origin[p.Input] = d.ID
				clone[p.Input] = p.PossibleClone
			}
		}
	}
	for i := range inv.Arrays {
		a := &inv.Arrays[i]
		counts := map[string]int{}
		for _, id := range a.Members {
			if id != "" {
				counts[origin[id]]++
			}
		}
		shared, repeat := false, false
		for j, id := range a.Members {
			if id == "" {
				continue
			}
			if counts[origin[id]] < 2 && !clone[id] {
				continue
			}
			shared = shared || counts[origin[id]] > 1
			repeat = repeat || clone[id]
			a.Members[j] = ""
			a.Excluded = append(a.Excluded, id)
		}
		if shared || repeat {
			if shared {
				a.Issues = append(a.Issues, "multiple active slots share one parent input")
			}
			if repeat {
				a.Issues = append(a.Issues, "repeated GPT disk or partition identity")
			}
			sort.Strings(a.Excluded)
			a.Excluded = slices.Compact(a.Excluded)
			a.Status, a.Clean, inv.Status = "ambiguous", false, "partial"
		}
	}
}
