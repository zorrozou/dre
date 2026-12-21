package lvm2

import (
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
)

// bind separates hypotheses by UUID, sequence and text identity. Device
// order, path hints and the largest sequence alone never select a mapping.
func bind(inv *c.LVMInventory) {
	inv.Status = "consistent"
	byID := map[string][]int{}
	versions := map[string][]string{}
	named := map[string]string{}
	digestToGroup := map[string]int{}
	for i, g := range inv.Groups {
		digestToGroup[g.Digest] = i
	}
	for i, p := range inv.Inputs {
		if p.Status != "identified" || len(p.Issues) > 0 {
			inv.Status = "partial"
		}
		if p.Status != "identified" {
			continue
		}
		byID[p.PV] = append(byID[p.PV], i)
		for _, a := range p.Areas {
			if a.Status != "verified" && a.Status != "ignored" {
				inv.Status = "partial"
			}
			for _, copy := range a.Copies {
				if copy.Status != "verified" || copy.Kind == "precommit" {
					inv.Status = "partial"
				}
			}
		}
		for _, digest := range committed(p) {
			g := &inv.Groups[digestToGroup[digest]]
			g.Committed = append(g.Committed, p.ID)
			if !slices.Contains(versions[g.ID], digest) {
				versions[g.ID] = append(versions[g.ID], digest)
			}
			if previous := named[g.Name]; previous != "" && previous != g.ID {
				reason(&inv.Issues, "same group name has different UUIDs")
				inv.Status = "partial"
			}
			named[g.Name] = g.ID
		}
	}
	if len(inv.Groups) == 0 {
		inv.Status = "unrecognized"
		return
	}
	for i := range inv.Groups {
		g := &inv.Groups[i]
		g.Status = "consistent"
		ambiguous := false
		degraded := len(g.Issues) > 0
		for j := range g.PVs {
			pv := &g.PVs[j]
			rows := byID[pv.ID]
			switch {
			case pv.Reason != "":
			case len(rows) == 0:
				pv.Reason = "PV unavailable"
			case len(rows) > 1:
				pv.Reason = "duplicate PV identifier"
				ambiguous = true
			default:
				disk := inv.Inputs[rows[0]]
				found := committed(disk)
				capacity := c.Span{Offset: pv.Start, Length: pv.Extents * g.ExtentBytes}
				switch {
				case len(found) == 0 && containsForeign(disk):
					pv.Reason = "conflicting PV identity in committed metadata"
				case len(found) > 1:
					pv.Reason = "different committed copies on one PV"
					ambiguous = true
				case len(found) == 1 && found[0] != g.Digest:
					pv.Reason = "PV belongs to another committed mapping"
				case len(disk.Data) != 1 || disk.Data[0].Offset != pv.Start || !disk.Data[0].Contains(capacity):
					pv.Reason = "physical extent area mismatch"
				case pv.DeviceBytes != 0 && pv.DeviceBytes != disk.DeviceBytes:
					pv.Reason = "device size mismatch"
				case len(disk.Issues) > 0:
					pv.Reason = "PV label or bounds uncertain"
				default:
					pv.Input = disk.ID
				}
			}
			if pv.Reason != "" {
				degraded = true
			}
		}
		for _, lv := range g.LVs {
			if len(lv.Issues) > 0 {
				degraded = true
			}
		}
		switch {
		case len(g.Committed) == 0 && g.Backup != "" && !ambiguous:
			g.Status = "external"
		case len(g.Committed) == 0:
			g.Status = "observation"
		case ambiguous || len(versions[g.ID]) > 1:
			g.Status = "ambiguous"
			if len(versions[g.ID]) > 1 {
				reason(&g.Issues, "different committed mappings for one group UUID")
			}
		case degraded:
			g.Status = "degraded"
		}
		if g.Status != "consistent" {
			inv.Status = "partial"
		}
	}
}

func containsForeign(p c.LVMInput) bool {
	for _, a := range p.Areas {
		for _, cp := range a.Copies {
			if cp.Kind == "commit" && cp.Status == "foreign" {
				return true
			}
		}
	}
	return false
}
