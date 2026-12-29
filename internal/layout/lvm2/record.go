package lvm2

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Preserve the exact encoding used during activation and by existing
// storage version keys. No inventory or underlying device is opened here.
func assemblyVersion(p c.LVMAssembly) (string, error) {
	g := p.Group
	identity, err := json.Marshal(struct {
		VG, LV, Digest string
		Snapshot       *c.LVMSnapshot
		Thin           *c.LVMThin `json:",omitempty"`
	}{g.ID, p.ID, g.Digest, p.Snapshot, p.Thin})
	if err != nil {
		return "", err
	}
	return digest(identity), nil
}

func validDigest(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}

// ValidParents checks the assignment and capacity of every bound PV.
// A missing PV can be documented but can never be attributed to a parent.
func ValidParents(p c.LVMAssembly, parents map[string]int64) bool {
	g := p.Group
	if len(g.PVs) == 0 || len(g.PVs) > 4096 || g.ExtentBytes <= 0 || g.ExtentBytes%512 != 0 {
		return false
	}
	seen := map[string]bool{}
	ids := map[string]bool{}
	for _, pv := range g.PVs {
		if idText(pv.ID) == "" || ids[pv.ID] || pv.Start <= 0 || pv.Start%512 != 0 || pv.Extents < 1 || pv.Extents > math.MaxUint32 || pv.Extents > (math.MaxInt64-pv.Start)/g.ExtentBytes {
			return false
		}
		ids[pv.ID] = true
		if pv.Input == "" {
			if pv.Reason == "" {
				return false
			}
			continue
		}
		n := parents[pv.Input]
		if n <= 0 || seen[pv.Input] || pv.Reason != "" || pv.Start+pv.Extents*g.ExtentBytes > n || pv.DeviceBytes < 0 || pv.DeviceBytes > n ||
			pv.DeviceBytes != 0 && pv.Start+pv.Extents*g.ExtentBytes > pv.DeviceBytes {
			return false
		}
		seen[pv.Input] = true
	}
	for _, id := range g.Committed {
		if parents[id] <= 0 {
			return false
		}
	}
	return g.Backup == "" || parents[g.Backup] > 0
}

// mappingDigest covers the decoded group and the actual assignment of
// PV IDs to view names. The text digest alone cannot attest to this binding.
func mappingDigest(g c.LVMGroup) string {
	b, e := json.Marshal(g)
	if e != nil || len(b) > maxObservation {
		return ""
	}
	return digest(b)
}

// ValidAssembly cross-checks offline labels against the selected plan,
// stored group and version. It cannot attest to the actual PV contents.
func ValidAssembly(p c.LVMAssembly, layer c.LayerSpec) bool {
	o := layer.LVM
	if layer.Kind != "lvm2" || o == nil || ValidateOptions(*o) != nil || layer.ID != p.View || layer.Length != 0 && layer.Length != p.Length ||
		p.LV != o.LV || o.ID != "" && p.ID != o.ID || idText(p.ID) == "" || idText(p.Group.ID) == "" || p.Length <= 0 || !validDigest(p.Group.Digest) ||
		o.MappingDigest != "" && o.MappingDigest != mappingDigest(p.Group) || !validDigest(p.InventoryDigest) || o.InventoryDigest != "" && o.InventoryDigest != p.InventoryDigest || p.Snapshot != nil && p.Thin != nil {
		return false
	}
	version, e := assemblyVersion(p)
	if e != nil || version != p.Version {
		return false
	}
	_, how, e := selectGroup(c.LVMInventory{Groups: []c.LVMGroup{p.Group}}, *o)
	if e != nil || how != p.Selection {
		return false
	}
	var found, pool *c.LVMVolume
	byName := make(map[string]*c.LVMVolume, len(p.Group.LVs))
	var relation *c.LVMSegment
	for i := range p.Group.LVs {
		v := &p.Group.LVs[i]
		if !validName(v.Name) || byName[v.Name] != nil {
			return false
		}
		byName[v.Name] = v
		if v.Name == p.LV || v.ID == p.ID {
			if found != nil || v.Name != p.LV || v.ID != p.ID || len(v.Issues) > 0 || len(v.Segments) == 0 || v.Size <= 0 {
				return false
			}
			found = v
		}
		if p.Thin != nil && v.Name == p.Thin.Pool {
			if pool != nil {
				return false
			}
			pool = v
		}
		for j := range v.Segments {
			s := &v.Segments[j]
			if s.Store == p.LV {
				if relation != nil || s.Kind != "snapshot" || len(v.Segments) != 1 || len(v.Issues) != 0 || s.Offset != 0 || s.Length != p.Length || v.Size != p.Length {
					return false
				}
				relation = s
			}
		}
	}
	if found == nil {
		return false
	}
	if a := p.Snapshot; a != nil {
		origin := byName[a.Origin]
		return origin != nil && origin.Visible && origin.Size >= p.Length && len(origin.Issues) == 0 && relation != nil && a.Store == p.LV && a.Origin == relation.Origin && validName(a.Origin) && a.Origin != a.Store &&
			a.Chunk > 0 && a.Chunk == relation.Unit && validDigest(a.TableDigest)
	}
	if relation != nil || !found.Visible || found.Size != p.Length {
		return false
	}
	s := found.Segments[0]
	if a := p.Thin; a != nil {
		if pool == nil || len(pool.Segments) != 1 || len(found.Segments) != 1 || s.Kind != "thin" || len(pool.Issues) != 0 {
			return false
		}
		seen := map[string]bool{found.Name: true}
		for name := a.Origin; name != ""; {
			parent := byName[name]
			if seen[name] || parent == nil || len(parent.Issues) != 0 || len(parent.Segments) != 1 {
				return false
			}
			step := parent.Segments[0]
			if step.Kind != "thin" || step.Pool != a.Pool || step.External != a.External {
				return false
			}
			seen[name] = true
			name = step.Origin
		}
		m := pool.Segments[0]
		return a.Capture == "unverified" && m.Kind == "thin-pool" && validName(a.Pool) && s.Pool == a.Pool && s.External == a.External && s.Device == a.Device &&
			s.Origin == a.Origin && (a.Origin == "" || validName(a.Origin) && a.Origin != found.Name) &&
			(a.External == "" || validName(a.External)) && m.Transaction == a.Transaction && s.Transaction == a.Created &&
			a.Chunk > 0 && m.Unit == a.Chunk && m.Metadata == a.Metadata && m.Data == a.Data && validDigest(a.Digest)
	}
	return s.Kind != "thin"
}
