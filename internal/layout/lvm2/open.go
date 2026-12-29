package lvm2

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

const Algorithm = "lvm-read/3"

func ValidateOptions(o c.LVMOptions) error {
	if !validName(o.LV) || o.VG != "" && idText(o.VG) == "" || o.ID != "" && idText(o.ID) == "" {
		return c.ErrRange
	}
	if o.Digest != "" {
		b, e := hex.DecodeString(o.Digest)
		if e != nil || len(b) != 32 || strings.ToLower(o.Digest) != o.Digest || o.VG == "" {
			return c.ErrRange
		}
	}
	if v := o.MappingDigest; v != "" && (!validDigest(v) || o.InventoryDigest == "") {
		return c.ErrRange
	}
	if v := o.InventoryDigest; v != "" && (!validDigest(v) || o.ID == "" || o.VG == "" || o.Digest == "" || o.Sequence == 0 || o.Backup != "") {
		return c.ErrRange
	}
	if o.Backup != "" && (o.Digest == "" || o.Sequence == 0 || o.VG == "") {
		return fmt.Errorf("%w: offline backup needs VG, sequence and digest", c.ErrGrant)
	}
	return nil
}

func selectGroup(inv c.LVMInventory, o c.LVMOptions) (c.LVMGroup, string, error) {
	var result c.LVMGroup
	method := "committed"
	for _, g := range inv.Groups {
		if o.VG != "" && g.ID != o.VG {
			continue
		}
		if o.Backup != "" {
			if g.Backup != o.Backup {
				continue
			}
			method = "external"
		} else if len(g.Committed) == 0 {
			continue
		}
		if o.Digest != "" && o.Digest != g.Digest {
			continue
		}
		if result.ID != "" {
			return c.LVMGroup{}, "", errSelection
		}
		result = g
	}
	if result.ID == "" {
		return result, "", errSelection
	}
	if o.Sequence != 0 && o.Sequence != result.Sequence {
		return result, "", c.ErrIdentity
	}
	if result.Status == "ambiguous" {
		if o.Digest == "" || o.Sequence == 0 {
			return result, "", errSelection
		}
		method = "pinned"
	}
	if o.Backup != "" && result.Status == "observation" {
		return result, "", errSelection
	}
	for _, issue := range result.Issues {
		if issue != "different committed mappings for one group UUID" {
			return result, "", errSelection
		}
	}
	return result, method, nil
}

type mapper struct {
	members  map[string]content.View
	physical map[string]c.LVMPhysical
	volumes  map[string]c.LVMVolume
	d        c.ViewDescriptor
	proof    *c.LVMAssembly
}

// Open inspects authorized parents and binds only the selected group. No
// location is taken from device-name hints or an unreferenced text record.
func Open(ctx context.Context, d c.ViewDescriptor, inputs map[string]content.View, o c.LVMOptions, required int64) (content.View, c.LVMAssembly, error) {
	p := c.LVMAssembly{View: d.ID}
	if d.ID == "" || d.Version == "" || required < 0 {
		return nil, p, c.ErrRange
	}
	if err := ValidateOptions(o); err != nil {
		return nil, p, err
	}
	inv, e := Inspect(ctx, inputs, c.LVMInspectOptions{Backup: o.Backup})
	if e != nil {
		return nil, p, e
	}
	raw, e := json.Marshal(inv)
	if e != nil {
		return nil, p, e
	}
	p.InventoryDigest = digest(raw)
	if o.InventoryDigest != "" && o.InventoryDigest != p.InventoryDigest {
		return nil, p, c.ErrIdentity
	}
	g, method, e := selectGroup(inv, o)
	if e != nil {
		return nil, p, e
	}
	if o.MappingDigest != "" && o.MappingDigest != mappingDigest(g) {
		return nil, p, c.ErrIdentity
	}
	p.Selection = method
	if method != "committed" {
		reason(&p.Issues, "operator-selected metadata requires independent file validation")
	}
	p.Group = g
	m := mapper{members: inputs, physical: map[string]c.LVMPhysical{}, volumes: map[string]c.LVMVolume{}, d: d, proof: &p}
	for _, pv := range g.PVs {
		m.physical[pv.Name] = pv
	}
	for _, lv := range g.LVs {
		m.volumes[lv.Name] = lv
	}
	lv, ok := m.volumes[o.LV]
	if !ok || len(lv.Issues) != 0 || lv.Size <= 0 {
		return nil, p, fmt.Errorf("%w: inaccessible or inconsistent logical volume", c.ErrGrant)
	}
	if o.ID != "" && lv.ID != o.ID {
		return nil, p, c.ErrIdentity
	}
	p.LV, p.ID, p.Length = lv.Name, lv.ID, lv.Size
	v, e := m.open(ctx, lv)
	if e != nil {
		return nil, p, e
	}
	if required != 0 && p.Length != required {
		return nil, p, c.ErrIdentity
	}
	p.Version, e = assemblyVersion(p)
	if e != nil {
		return nil, p, e
	}
	d.Read = c.Span{Length: p.Length}
	d.Version = v.Descriptor().Version
	d.Parents = slices.Clone(d.Parents)
	return &volumeView{View: v, d: d}, p, nil
}

// A plain striped segment cannot give two different owners the same
// physical extent. Check the whole declaration, including hidden LVs.
// Snapshots and thin mappings reference an LV, not the same PV twice.
func auditClaims(g *c.LVMGroup) {
	type claim struct {
		start, end int64
		owner      int
	}
	byPV := map[string][]claim{}
	for i, lv := range g.LVs {
		for _, s := range lv.Segments {
			for _, col := range s.Columns {
				n := s.Length / g.ExtentBytes / int64(len(s.Columns))
				byPV[col.PV] = append(byPV[col.PV], claim{col.Start, col.Start + n, i})
			}
		}
	}
	for _, a := range byPV {
		sort.SliceStable(a, func(i, j int) bool { return a[i].start < a[j].start })
		var high claim
		for _, x := range a {
			if x.start < high.end {
				reason(&g.LVs[high.owner].Issues, "overlapping physical extents")
				reason(&g.LVs[x.owner].Issues, "overlapping physical extents")
				if g.Status == "consistent" {
					g.Status = "degraded"
				}
			}
			if x.end > high.end {
				high = x
			}
		}
	}
}

func snapshotRelation(g c.LVMGroup, lv c.LVMVolume) (*c.LVMVolume, error) {
	// Snapshots are named after a backing LV in the metadata. The public
	// length belongs to the snapshot relation rather than the private store.
	var relation *c.LVMVolume
	for i := range g.LVs {
		other := &g.LVs[i]
		for _, s := range other.Segments {
			if s.Store == lv.Name {
				if relation != nil || s.Kind != "snapshot" || len(other.Segments) != 1 || len(other.Issues) != 0 {
					return nil, c.ErrGrant
				}
				relation = other
			}
			if s.Metadata == lv.Name || s.Data == lv.Name || s.Pool == lv.Name || s.Kind == "snapshot-merge" && s.Origin == lv.Name {
				return nil, fmt.Errorf("%w: LV requires a specialized mapping", c.ErrGrant)
			}
		}
	}
	return relation, nil
}

func (m *mapper) open(ctx context.Context, lv c.LVMVolume) (content.View, error) {
	relation, err := snapshotRelation(m.proof.Group, lv)
	if err != nil {
		return nil, err
	}
	if relation != nil {
		return m.snapshot(ctx, lv, *relation)
	}
	if !lv.Visible {
		return nil, c.ErrGrant
	}
	for _, s := range lv.Segments {
		if s.Kind == "thin" {
			if len(lv.Segments) != 1 {
				return nil, c.ErrGrant
			}
			return m.thin(ctx, lv)
		}
		if s.Kind == "thin-pool" || s.Kind == "thin-merge" {
			return nil, c.ErrGrant
		}
	}
	return m.base(ctx, lv, true)
}

func (m *mapper) base(ctx context.Context, lv c.LVMVolume, partial bool) (content.View, error) {
	if lv.Size <= 0 || len(lv.Issues) != 0 {
		return nil, c.ErrGrant
	}
	bindings := map[string]content.MapMember{}
	var sections []content.Section
	readable := false
	for _, s := range lv.Segments {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		section := content.Section{Logical: s.Span}
		switch s.Kind {
		case "striped":
			section.Unit = s.Unit
			for _, col := range s.Columns {
				pv, ok := m.physical[col.PV]
				if !ok {
					return nil, c.ErrCorrupt
				}
				if pv.Input == "" {
					why := fmt.Sprintf("PV %s: %s", pv.ID, pv.Reason)
					section.Columns = append(section.Columns, content.Column{State: c.Missing, Reason: why})
					reason(&m.proof.Issues, why)
					continue
				}
				v := m.members[pv.Input]
				if v == nil {
					return nil, c.ErrIdentity
				}
				md := v.Descriptor()
				bindings[pv.Input] = content.MapMember{Size: md.Read.Length, Version: md.Version, View: v}
				off := pv.Start + col.Start*m.proof.Group.ExtentBytes
				section.Columns = append(section.Columns, content.Column{State: c.Data, Member: pv.Input, Physical: off})
				readable = true
			}
		case "zero":
			section.Columns = []content.Column{{State: c.Zero, Reason: "explicit LVM zero segment"}}
			readable = true
		case "error":
			section.Columns = []content.Column{{State: c.Unreadable, Reason: "explicit LVM error segment"}}
		default:
			if !partial {
				return nil, fmt.Errorf("%w: unsupported LV dependency %s", c.ErrGrant, s.Kind)
			}
			why := "unsupported LVM segment " + s.Kind
			reason(&m.proof.Issues, why)
			section.Columns = []content.Column{{State: c.Missing, Reason: why}}
		}
		sections = append(sections, section)
	}
	if !readable && partial {
		return nil, fmt.Errorf("%w: no supported logical volume segments", c.ErrGrant)
	}
	d := m.d
	d.ID = m.d.ID + "/" + lv.ID
	d.Version = m.d.Version + "/" + m.proof.Group.Digest
	d.Read = c.Span{Length: lv.Size}
	d.Parents = slices.Clone(d.Parents)
	return content.NewAddressMap(d, bindings, sections)
}

type volumeView struct {
	content.View
	d c.ViewDescriptor
}

func (v *volumeView) Descriptor() c.ViewDescriptor {
	d := v.d
	d.Parents = slices.Clone(d.Parents)
	return d
}
