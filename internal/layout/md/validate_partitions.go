package md

import (
	"encoding/hex"
	"reflect"

	c "github.com/zorrozou/dre/internal/contracts"
)

// ValidPartitionReport checks the probe windows against their parent grants,
// then recomputes membership and exclusions. It cannot attest to the original
// sectors. A resume separately reads and compares those observations.
func ValidPartitionReport(inv *c.MDInventory, sizes map[string]int64) bool {
	return validReport(inv, sizes, true)
}

// ValidDirectReport recomputes membership against the original input
// sizes. Logical inputs may be bounded member ranges.
func ValidDirectReport(inv *c.MDInventory, sizes map[string]int64) bool {
	return inv != nil && len(inv.Disks) == 0 && validReport(inv, sizes, false)
}

// ValidAssembly verifies a saved array without touching a source. Rebuild
// membership from the probes, then run the same layout, zone and reshape
// decisions as Open. A nil reader map is used only by this offline check.
func ValidAssembly(proof *c.Assembly, layer c.LayerSpec, parents map[string]int64) bool {
	if proof == nil || layer.Kind != "md" || proof.View == "" || proof.View != layer.ID || proof.Length <= 0 || len(proof.Inventory.Disks) != 0 ||
		len(parents) != len(layer.Inputs) || len(parents) == 0 || layer.Length < 0 {
		return false
	}
	var opt c.MDOptions
	if layer.MD != nil {
		opt = *layer.MD
	}
	if ValidateOptions(opt) != nil || !validReport(&proof.Inventory, parents, false) {
		return false
	}
	_, want, err := resolve(c.ViewDescriptor{ID: layer.ID}, nil, proof.Inventory, opt, layer.Length)
	return err == nil && reflect.DeepEqual(*proof, want)
}

func validReport(inv *c.MDInventory, sizes map[string]int64, partitions bool) bool {
	if inv == nil || len(sizes) > maxSlots || len(inv.Inputs) != len(sizes) {
		return false
	}
	for i, m := range inv.Inputs {
		if m.Size <= 0 || m.Size != sizes[m.ID] || i > 0 && inv.Inputs[i-1].ID >= m.ID {
			return false
		}
		w := c.Span{Length: m.Size}
		windows := probeWindows(w)
		if len(windows) != len(m.Probes) || m.Status != inputStatus(m.Probes) {
			return false
		}
		for j, p := range m.Probes {
			a := windows[j]
			if p.Offset != a.Offset || p.Length != a.Length || p.Version != a.Version {
				return false
			}
			if (p.Record != nil) != (p.Status == "valid") || (p.Reason != "") != (p.Status == "invalid") {
				return false
			}
			switch p.Status {
			case "unavailable", "absent":
				if p.Digest != "" {
					return false
				}
			case "invalid", "valid":
				if !hexText(p.Digest, 64) {
					return false
				}
			default:
				return false
			}
			if r := p.Record; r != nil && !validPartitionRecord(r, w) {
				return false
			}
		}
	}
	derived := c.MDInventory{Disks: inv.Disks, Inputs: inv.Inputs}
	group(&derived)
	if partitions {
		restrictPartitions(&derived)
	}
	return inv.Status == derived.Status && reflect.DeepEqual(inv.Arrays, derived.Arrays)
}

func hexText(s string, n int) bool {
	if len(s) != n {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}

func validPartitionRecord(r *c.MDRecord, w c.Span) bool {
	if r.Count < 1 || r.Count > maxSlots || !hexText(r.Array, 32) || !hexText(r.RoleMap, 64) || r.Device != "" && !hexText(r.Device, 32) {
		return false
	}
	if ch := r.Change; ch != nil && (ch.Delta < -maxSlots || ch.Delta > maxSlots || r.Count-ch.Delta < 1 || r.Count-ch.Delta > maxSlots) {
		return false
	}
	// Keep diagnostics from geometry on a private copy. Input slices must
	// remain untouched by an offline query.
	copyRecord := *r
	copyRecord.Issues = nil
	if geometry(&copyRecord, w) != nil || r.Slot < -1 || r.Slot >= slotCount(r) {
		return false
	}
	switch r.Role {
	case "active", "recovering":
		return r.Slot >= 0 && r.Recovered >= 0 && r.Recovered <= r.Component
	case "replacement":
		return true
	case "spare", "faulty", "removed", "journal":
		return r.Slot == -1
	default:
		return false
	}
}
