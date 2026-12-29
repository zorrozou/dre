package lvm2

import (
	"math"
	"reflect"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
)

// ValidPartitionReport replays PV-to-group assignment from the saved
// observations. It neither follows paths nor asserts that metadata is fresh.
func ValidPartitionReport(inv *c.LVMInventory, sizes map[string]int64, opts c.LVMInspectOptions) bool {
	return validReport(inv, sizes, opts, true)
}
func validReport(inv *c.LVMInventory, sizes map[string]int64, opts c.LVMInspectOptions, partitions bool) bool {
	if inv == nil || len(sizes) > 256 || len(inv.Inputs) != len(sizes) || len(inv.Groups) > 256 {
		return false
	}
	trial := c.LVMInventory{Disks: inv.Disks, Inputs: inv.Inputs, Groups: slices.Clone(inv.Groups)}
	byDigest := map[string]*c.LVMGroup{}
	for i := range trial.Groups {
		g := &trial.Groups[i]
		if idText(g.ID) == "" || g.Sequence == 0 || g.ExtentBytes <= 0 || g.ExtentBytes%512 != 0 ||
			!validDigest(g.Digest) || byDigest[g.Digest] != nil || len(g.PVs) < 1 || len(g.PVs) > 4096 {
			return false
		}
		if i > 0 {
			a := trial.Groups[i-1]
			if g.ID < a.ID || g.ID == a.ID && (g.Sequence < a.Sequence || g.Sequence == a.Sequence && g.Digest <= a.Digest) {
				return false
			}
		}
		g.Backup, g.Committed, g.Issues = "", nil, nil
		for _, s := range inv.Groups[i].Issues {
			if s == "nonstandard VG state" || s == "invalid snapshot association" {
				reason(&g.Issues, s)
			}
		}
		seen := map[string]bool{}
		g.PVs = slices.Clone(g.PVs)
		for j := range g.PVs {
			p := &g.PVs[j]
			if idText(p.ID) == "" || seen[p.ID] || p.Start <= 0 || p.Start%512 != 0 || p.Extents < 1 || p.Extents > math.MaxUint32 ||
				p.Extents > (math.MaxInt64-p.Start)/g.ExtentBytes || p.DeviceBytes < 0 || p.DeviceBytes != 0 && p.Start+p.Extents*g.ExtentBytes > p.DeviceBytes {
				return false
			}
			seen[p.ID] = true
			p.Input = ""
			if p.Reason != "PV marked missing" {
				p.Reason = ""
			}
		}
		if !validMemberVolumes(g) {
			return false
		}
		byDigest[g.Digest] = g
	}
	found := map[string]bool{}
	check := func(cp c.LVMCopy, x c.LVMInput) bool {
		if cp.Status == "invalid" || cp.Status == "unavailable" {
			if cp.Kind != "commit" && cp.Kind != "precommit" && cp.Kind != "ignored" && cp.Kind != "backup" {
				return false
			}
			return cp.VG == "" && cp.Sequence == 0 && cp.Reason != ""
		}
		g := byDigest[cp.Digest]
		if g == nil || cp.VG != g.ID || cp.Sequence != g.Sequence {
			return false
		}
		found[g.Digest] = true
		switch cp.Kind {
		case "backup":
			g.Backup = x.ID
			return cp.Status == "external"
		case "history":
			return opts.History && cp.Status == "unverified"
		case "commit", "precommit", "ignored":
			member := slices.ContainsFunc(g.PVs, func(p c.LVMPhysical) bool { return p.ID == x.PV })
			return member && cp.Status == "verified" || !member && cp.Status == "foreign"
		}
		return false
	}
	for i, x := range inv.Inputs {
		if x.Size <= 0 || sizes[x.ID] != x.Size || i > 0 && inv.Inputs[i-1].ID >= x.ID {
			return false
		}
		if x.ID == opts.Backup {
			b := x.Backup
			if x.Status != "backup" || b == nil || x.LabelSector != -1 || x.PV != "" || len(x.Data)+len(x.Areas) != 0 ||
				b.Kind != "backup" || len(b.Ranges) != 1 || b.Ranges[0] != (c.Span{Length: x.Size}) || !check(*b, x) {
				return false
			}
			continue
		}
		if x.Backup != nil || !validLabelReport(x, opts.History, check) {
			return false
		}
	}
	if len(found) != len(byDigest) {
		return false
	}
	bind(&trial)
	if partitions {
		restrictPartitions(&trial)
	}
	return trial.Status == inv.Status && slices.Equal(trial.Issues, inv.Issues) && reflect.DeepEqual(trial.Groups, inv.Groups)
}

func validLabelReport(x c.LVMInput, history bool, check func(c.LVMCopy, c.LVMInput) bool) bool {
	switch x.Status {
	case "unrecognized", "unavailable", "invalid", "ambiguous":
		return x.PV == "" && x.DeviceBytes == 0 && x.LabelDigest == "" && x.LabelSector == -1 && len(x.Areas)+len(x.Data) == 0
	case "identified":
	default:
		return false
	}
	if idText(x.PV) == "" || !validDigest(x.LabelDigest) || x.LabelSector < 0 || x.LabelSector > 3 || x.Size < int64(x.LabelSector+1)*512 ||
		x.DeviceBytes < 2048 || x.DeviceBytes > x.Size && len(x.Issues) == 0 || len(x.Areas) > 2 || len(x.Data) < 1 || len(x.Data) > 28 {
		return false
	}
	bound := c.Span{Length: x.DeviceBytes}
	parts := slices.Clone(x.Data)
	for _, a := range x.Areas {
		parts = append(parts, a.Span)
	}
	for i, s := range parts {
		if !bound.Contains(s) || s.Offset < 2048 || s.Offset%512 != 0 {
			return false
		}
		for _, prior := range parts[:i] {
			if s.Offset < prior.End() && prior.Offset < s.End() {
				return false
			}
		}
	}
	for _, a := range x.Areas {
		if a.Length < 1024 || a.Length%512 != 0 {
			return false
		}
		if a.Status == "unavailable" && a.Digest == "" {
			if len(a.Copies) > 0 || a.Reason == "" {
				return false
			}
			continue
		}
		if a.End() > x.Size || !validDigest(a.Digest) {
			return false
		}
		expected := "empty"
		for i, cp := range a.Copies {
			if cp.Kind == "backup" || cp.Kind == "history" && !history || !check(cp, x) {
				return false
			}
			if cp.Kind == "commit" {
				if i != 0 {
					return false
				}
				expected = cp.Status
			}
			if cp.Kind == "ignored" && i == 0 {
				expected = cp.Status
				if cp.Status == "verified" {
					expected = "ignored"
				}
			}
			if len(cp.Ranges) == 0 && cp.Status == "invalid" {
				continue
			}
			if len(cp.Ranges) < 1 || len(cp.Ranges) > 2 {
				return false
			}
			var n uint64
			for _, part := range cp.Ranges {
				if !a.Span.Contains(part) {
					return false
				}
				n += uint64(part.Length)
			}
			pieces, e := ranges(a.Span, uint64(cp.Ranges[0].Offset-a.Offset), n)
			if e != nil || !slices.Equal(pieces, cp.Ranges) {
				return false
			}
		}
		if a.Status != expected && !(a.Status == "invalid" && a.Reason != "") && !(len(a.Copies) > 0 && a.Copies[0].Kind == "ignored" && a.Status == "empty") {
			return false
		}
	}
	return true
}

// Check segment shape before recomputing physical overlaps. Preserve
// partial layouts: a gap between segments is allowed only with a warning.
func validMemberVolumes(g *c.LVMGroup) bool {
	if len(g.LVs) > 4096 || !validName(g.Name) {
		return false
	}
	limits := map[string]int64{}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, p := range g.PVs {
		if !validName(p.Name) || limits[p.Name] != 0 {
			return false
		}
		limits[p.Name] = p.Extents
		ids[p.ID] = true
	}
	g.LVs = slices.Clone(g.LVs)
	for i := range g.LVs {
		lv := &g.LVs[i]
		if !validName(lv.Name) || names[lv.Name] || idText(lv.ID) == "" || ids[lv.ID] {
			return false
		}
		names[lv.Name], ids[lv.ID] = true, true
		lv.Issues = slices.Clone(lv.Issues)
	}
	for _, lv := range g.LVs {
		end := int64(0)
		for i, s := range lv.Segments {
			if !s.Valid() || !validName(s.Kind) || s.Offset%g.ExtentBytes != 0 || s.Length%g.ExtentBytes != 0 ||
				s.Length/g.ExtentBytes > math.MaxUint32 || i > 0 && lv.Segments[i-1].Offset > s.Offset ||
				s.Offset != end && len(lv.Issues) == 0 {
				return false
			}
			end = max(end, s.End())
			if s.Kind != "striped" && len(s.Columns) != 0 {
				return false
			}
			for _, ref := range []string{s.Origin, s.Store, s.Pool, s.Metadata, s.Data, s.External} {
				if ref != "" && (!validName(ref) || len(lv.Issues) == 0 && (ref == lv.Name || !names[ref])) {
					return false
				}
			}
			switch s.Kind {
			case "striped":
				n := int64(len(s.Columns))
				count := s.Length / g.ExtentBytes
				if n < 1 || n > 256 || count%n != 0 || n == 1 && s.Unit != 0 || n > 1 && (s.Unit < 512 || s.Unit&(s.Unit-1) != 0 || s.Length/n%s.Unit != 0) {
					return false
				}
				for _, col := range s.Columns {
					if col.Start < 0 || col.Start > limits[col.PV]-count/n {
						return false
					}
				}
			case "snapshot", "snapshot-merge":
				// A literal unsupported type may carry no decoded relationship.
				if s.Kind == "snapshot-merge" && s.Origin == "" && s.Store == "" && s.Unit == 0 {
					continue
				}
				if s.Origin == "" || s.Store == "" || s.Origin == s.Store || s.Unit < 512 || s.Unit&(s.Unit-1) != 0 {
					return false
				}
			case "thin", "thin-merge":
				if s.Kind == "thin-merge" && s.Pool == "" && s.Origin == "" && s.External == "" && s.Device == 0 && s.Transaction == 0 {
					continue
				}
				if s.Pool == "" || s.Device > 0xffffff {
					return false
				}
			case "thin-pool":
				if s.Data == "" || s.Metadata == "" || s.Data == s.Metadata || s.Unit < 512 || s.Unit%512 != 0 {
					return false
				}
			}
		}
		if lv.Size != end || end == 0 && len(lv.Issues) == 0 {
			return false
		}
	}
	auditClaims(g)
	return true
}
