package lvm2

import (
	"encoding/json"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Proposal selects one consistent committed group and a public logical
// view from a saved inspection. The output binds every selected PV's
// label and referenced metadata as well as the exact VG text. Pool and
// snapshot contents remain subject to verification when actually opened.
func Proposal(inv c.LVMInventory, key, name string) (c.LVMOptions, int64, []string, error) {
	var zero c.LVMOptions
	if !validDigest(key) || !validName(name) || len(inv.Groups) == 0 || len(inv.Groups) > 256 || len(inv.Inputs) > 256 {
		return zero, 0, nil, c.ErrRange
	}
	var g c.LVMGroup
	for _, item := range inv.Groups {
		if item.Digest == key {
			if g.ID != "" {
				return zero, 0, nil, c.ErrGrant
			}
			g = item
		}
	}
	if g.ID == "" || g.Status != "consistent" || len(g.Issues) > 0 || len(g.Committed) == 0 || len(g.PVs) == 0 || len(g.PVs) > 256 || g.Backup != "" {
		return zero, 0, nil, c.ErrGrant
	}
	var ids []string
	selected := map[string]bool{}
	for _, p := range g.PVs {
		if p.Input == "" || selected[p.Input] || p.Reason != "" {
			return zero, 0, nil, c.ErrGrant
		}
		selected[p.Input] = true
		ids = append(ids, p.Input)
	}
	// Partition tables are separate evidence. The mapper will inspect the
	// PV views directly, ordered by input name and without historical search.
	part := c.LVMInventory{Status: "consistent", Groups: []c.LVMGroup{g}}
	sizes := map[string]int64{}
	for _, x := range inv.Inputs {
		if !selected[x.ID] {
			continue
		}
		if x.Status != "identified" || x.Size <= 0 || sizes[x.ID] != 0 {
			return zero, 0, nil, c.ErrGrant
		}
		sizes[x.ID] = x.Size
		part.Inputs = append(part.Inputs, x)
	}
	if len(sizes) != len(ids) || !validReport(&part, sizes, c.LVMInspectOptions{}, false) {
		return zero, 0, nil, c.ErrGrant
	}
	var lv c.LVMVolume
	for _, v := range g.LVs {
		if v.Name == name {
			lv = v
		}
	}
	if lv.ID == "" || lv.Size <= 0 || len(lv.Issues) != 0 || len(lv.Segments) == 0 {
		return zero, 0, nil, c.ErrGrant
	}
	relation, err := snapshotRelation(g, lv)
	if err != nil {
		return zero, 0, nil, err
	}
	n := lv.Size
	if relation != nil {
		n = relation.Size
	} else {
		if !lv.Visible {
			return zero, 0, nil, c.ErrGrant
		}
		for _, s := range lv.Segments {
			if s.Kind != "striped" && (s.Kind != "thin" || len(lv.Segments) != 1) {
				return zero, 0, nil, c.ErrGrant
			}
		}
	}
	b, err := json.Marshal(part)
	if err != nil || len(b) > maxObservation {
		return zero, 0, nil, c.ErrBudget
	}
	opt := c.LVMOptions{VG: g.ID, LV: name, ID: lv.ID, Sequence: g.Sequence, Digest: g.Digest, InventoryDigest: digest(b), MappingDigest: mappingDigest(g)}
	if e := ValidateOptions(opt); e != nil {
		return zero, 0, nil, e
	}
	return opt, n, ids, nil
}

// ValidDirectReport checks a non-partitioned inspection of ordinary PV
// inputs against their full, authorized lengths.
func ValidDirectReport(inv *c.LVMInventory, sizes map[string]int64) bool {
	return inv != nil && len(inv.Disks) == 0 && validReport(inv, sizes, c.LVMInspectOptions{}, false)
}
