package lvm2

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
)

const sector int64 = 512

func idText(s string) string {
	if len(s) != 38 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		switch i {
		case 6, 11, 16, 21, 26, 31:
			if s[i] != '-' {
				return ""
			}
		default:
			v := s[i]
			if !(v >= '0' && v <= '9' || v >= 'a' && v <= 'z' || v >= 'A' && v <= 'Z' || v == '!' || v == '#') {
				return ""
			}
		}
	}
	return s
}

func mul(a, b int64) (int64, error) {
	if a < 0 || b <= 0 || a > math.MaxInt64/b {
		return 0, errValue
	}
	return a * b, nil
}
func unit(t tree, name string) (int64, error) {
	n, e := t.num(name)
	if e != nil || n == 0 {
		return 0, errValue
	}
	return mul(n, sector)
}
func reason(list *[]string, s string) {
	if len(*list) < 32 && !slices.Contains(*list, s) {
		*list = append(*list, s)
	}
}

func decodeVG(text []byte) (c.LVMGroup, error) {
	var g c.LVMGroup
	root, e := parseText(text)
	if e != nil {
		return g, e
	}
	v, e := root.num("version")
	names := root.children()
	if e != nil || v != 1 || root.str("contents") != "Text Format Volume Group" || len(names) != 1 {
		return g, errValue
	}
	g.Name = names[0]
	vg := root[g.Name].block
	g.ID = idText(vg.str("id"))
	seq, e := vg.num("seqno")
	if e != nil || seq <= 0 || g.ID == "" || vg.str("format") != "" && vg.str("format") != "lvm2" {
		return g, errValue
	}
	g.Sequence = uint64(seq)
	if g.ExtentBytes, e = unit(vg, "extent_size"); e != nil {
		return g, e
	}
	if vg.has("status", "EXPORTED") || vg.has("status", "PARTIAL") || vg.has("status", "PVMOVE") {
		reason(&g.Issues, "nonstandard VG state")
	}
	pvs := vg["physical_volumes"].block
	pnames := pvs.children()
	if len(pnames) == 0 || len(pnames) > 4096 || len(pnames) != len(pvs) {
		return g, errValue
	}
	unique := map[string]bool{}
	limits := map[string]int64{}
	for _, key := range pnames {
		p := pvs[key].block
		x := c.LVMPhysical{Name: key, ID: idText(p.str("id"))}
		if x.ID == "" || unique[x.ID] {
			return g, errValue
		}
		unique[x.ID] = true
		x.Start, e = unit(p, "pe_start")
		if e != nil {
			return g, e
		}
		x.Extents, e = p.num("pe_count")
		if e != nil || x.Extents < 1 || x.Extents > math.MaxUint32 {
			return g, errValue
		}
		dev, e := p.optional("dev_size")
		if e != nil {
			return g, e
		}
		if x.DeviceBytes, e = mul(dev, sector); e != nil {
			return g, e
		}
		size, e := mul(x.Extents, g.ExtentBytes)
		if e != nil || x.Start > math.MaxInt64-size || x.DeviceBytes != 0 && x.Start+size > x.DeviceBytes {
			return g, errValue
		}
		if p.has("status", "MISSING") || p.has("flags", "MISSING") {
			x.Reason = "PV marked missing"
		}
		g.PVs = append(g.PVs, x)
		limits[key] = x.Extents
	}
	lvs := vg["logical_volumes"].block
	lnames := lvs.children()
	if len(lnames) > 4096 || len(lnames) != len(lvs) {
		return g, errValue
	}
	for _, key := range lnames {
		node := lvs[key].block
		lv := c.LVMVolume{Name: key, ID: idText(node.str("id")), Visible: node.has("status", "VISIBLE")}
		if unique[lv.ID] || lv.ID == "" {
			return g, errValue
		}
		unique[lv.ID] = true
		if node.has("status", "PVMOVE") || node.has("status", "CONVERTING") || node.has("status", "MERGING") {
			reason(&lv.Issues, "LV transition in progress")
		}
		count, e := node.num("segment_count")
		kids := node.children()
		if e != nil || count != int64(len(kids)) || count <= 0 || count > 16384 {
			reason(&lv.Issues, "segment count mismatch")
		}
		for _, id := range kids {
			if !strings.HasPrefix(id, "segment") {
				reason(&lv.Issues, "unknown LV subsection")
				continue
			}
			s, e := decodeSegment(node[id].block, g.ExtentBytes, limits)
			if e != nil {
				if s.Kind == "snapshot" || s.Kind == "snapshot-merge" {
					reason(&g.Issues, "invalid snapshot association")
				}
				reason(&lv.Issues, fmt.Sprintf("%s: invalid segment geometry or references", id))
				continue
			}
			lv.Segments = append(lv.Segments, s)
		}
		sort.Slice(lv.Segments, func(i, j int) bool { return lv.Segments[i].Offset < lv.Segments[j].Offset })
		for _, s := range lv.Segments {
			if s.Offset != lv.Size {
				reason(&lv.Issues, "noncontiguous or overlapping LV segments")
			}
			lv.Size = max(lv.Size, s.End())
			for _, key := range []string{s.Origin, s.Store, s.Pool, s.Metadata, s.Data, s.External} {
				if key != "" && (lvs[key].block == nil || key == lv.Name) {
					reason(&lv.Issues, "invalid LV dependency")
				}
			}
		}
		g.LVs = append(g.LVs, lv)
	}
	auditClaims(&g)
	return g, nil
}

func decodeSegment(t tree, extent int64, pvs map[string]int64) (c.LVMSegment, error) {
	s := c.LVMSegment{Kind: t.str("type")}
	n, e := t.num("start_extent")
	if e != nil || !validName(s.Kind) {
		return s, errValue
	}
	if s.Offset, e = mul(n, extent); e != nil {
		return s, e
	}
	count, e := t.num("extent_count")
	if e != nil || count < 1 || count > math.MaxUint32 {
		return s, errValue
	}
	if s.Length, e = mul(count, extent); e != nil || !s.Valid() {
		return s, errValue
	}
	switch s.Kind {
	case "striped":
		width, e := t.num("stripe_count")
		columns := t["stripes"].list
		if e != nil || width < 1 || width > 256 || int64(len(columns)) != width*2 || count%width != 0 {
			return s, errValue
		}
		if width > 1 {
			s.Unit, e = unit(t, "stripe_size")
			if e != nil || s.Unit&(s.Unit-1) != 0 || s.Length/width%s.Unit != 0 {
				return s, errValue
			}
		}
		for i := 0; i < len(columns); i += 2 {
			pv := columns[i]
			base, e := columns[i+1].number()
			if e != nil || !pv.quoted || !validName(pv.text) || base > pvs[pv.text]-count/width {
				return s, errValue
			}
			s.Columns = append(s.Columns, c.LVMColumn{PV: pv.text, Start: base})
		}
	case "snapshot":
		s.Unit, e = unit(t, "chunk_size")
		s.Origin, s.Store = t.str("origin"), t.str("cow_store")
		if t.str("merging_store") != "" {
			s.Kind = "snapshot-merge"
			s.Store = t.str("merging_store")
		}
		if e != nil || !validName(s.Origin) || !validName(s.Store) || s.Origin == s.Store || s.Unit&(s.Unit-1) != 0 {
			return s, errValue
		}
	case "thin", "thin-pool":
		seq, e := t.num("transaction_id")
		if e != nil {
			return s, e
		}
		s.Transaction = uint64(seq)
		if s.Kind == "thin" {
			s.Pool, s.External, s.Origin = t.str("thin_pool"), t.str("external_origin"), t.str("origin")
			num, e := t.num("device_id")
			if e != nil || num > 0xffffff || !validName(s.Pool) || s.External != "" && !validName(s.External) || s.Origin != "" && !validName(s.Origin) {
				return s, errValue
			}
			for _, field := range []string{"external_origin", "origin"} {
				if _, present := t[field]; present && !validName(t.str(field)) {
					return s, errValue
				}
			}
			s.Device = uint32(num)
			if _, merging := t["merge"]; merging {
				s.Kind = "thin-merge"
			}
		} else {
			// Pending pool messages would change the selected transaction.
			if len(t.children()) != 0 {
				return s, errValue
			}
			s.Unit, e = unit(t, "chunk_size")
			s.Data, s.Metadata = t.str("pool"), t.str("metadata")
			if e != nil || !validName(s.Data) || !validName(s.Metadata) || s.Data == s.Metadata {
				return s, errValue
			}
		}
	}
	return s, nil
}
