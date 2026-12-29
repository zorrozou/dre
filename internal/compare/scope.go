// Package compare describes differences between previously published
// receipts. It never opens source files, combines data or grants access.
package compare

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

// Addition identifies a newly admitted slot. A member that was supplied
// but excluded by the MD resolver cannot be counted as a restored slot.
type Addition struct {
	View   string `json:"view"`
	Array  string `json:"array"`
	Slot   int    `json:"slot"`
	Member string `json:"member"`
}

func validate(st *job.State) error {
	p, s := st.Plan, st.Report.Summary
	if st.Phase != "done" || s.Status != "completed" && s.Status != "partial" || st.Staging != nil || st.Pending != nil || st.Cleanup != "" {
		return fmt.Errorf("%w: compare finished jobs only", c.ErrGrant)
	}
	q := p.Request
	if q.ProbeBackups || len(q.ProbeBlockSizes) > 0 || q.ListOnly || s.ListOnly || q.ReportOnly || s.ReportOnly || q.LayoutOnly || q.FindVolumes || q.InspectMD || q.InspectLVM || q.InspectAllocation.Valid() {
		return fmt.Errorf("%w: compare delivery jobs only", c.ErrGrant)
	}
	if !st.ValidBatch() || !st.ValidCopyState() || !st.ValidTrimState() || p.ID != s.JobID || s.Delivered != len(st.Report.Receipts) || s.Candidates != len(st.Report.Candidates) || s.Written < 0 {
		return c.ErrCorrupt
	}
	p.ID = ""
	b, e := json.Marshal(p)
	if e != nil {
		return c.ErrCorrupt
	}
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != s.JobID {
		return c.ErrCorrupt
	}
	return nil
}

func normalized(q c.Request) c.Request {
	// These do not affect an already completed selection or its logical address space.
	q.Storage = nil
	q.Output = ""
	q.Budget = c.Budget{}
	q.MemberReadRates = nil
	q.PortableNames = false
	q.JoinFragments = false
	q.CopyToLimit = false
	q.Jobs = 0
	q.FromIndex = ""
	q.SaveIndex = false
	q.Gaps = nil
	return q
}

func membership(a c.Assembly) (c.MDArray, bool) {
	var match *c.MDArray
	for i := range a.Inventory.Arrays {
		current := &a.Inventory.Arrays[i]
		if current.Array == a.Array {
			if match != nil {
				return c.MDArray{}, false
			}
			match = current
		}
	}
	if match == nil || len(match.Members) == 0 || a.Level != match.Level {
		return c.MDArray{}, false
	}
	return *match, true
}

func mdSlots(a, b c.Assembly) ([]Addition, error) {
	x, ok := membership(a)
	y, valid := membership(b)
	if !ok || !valid || len(x.Members) != len(y.Members) || a.View != b.View || a.Array != b.Array || a.Length != b.Length || !reflect.DeepEqual(a.Regions, b.Regions) || !reflect.DeepEqual(a.Zones, b.Zones) {
		return nil, c.ErrIdentity
	}
	before, after := x.Members, y.Members
	x.Members, y.Members = nil, nil
	x.Excluded, y.Excluded = nil, nil
	x.Status, y.Status = "", ""
	x.Issues, y.Issues = nil, nil
	if !reflect.DeepEqual(x, y) {
		return nil, c.ErrIdentity
	}
	var changes []Addition
	for i, id := range after {
		if before[i] == id {
			continue
		}
		if before[i] != "" || id == "" {
			return nil, c.ErrIdentity
		}
		changes = append(changes, Addition{a.View, a.Array, i, id})
	}
	return changes, nil
}

// Require all original physical identities, roles and ranges. Permit
// additions only as direct inputs filling formerly empty MD slots.
func compatibleMembers(a, b c.PlanSpec, additions []Addition) bool {
	x, y := a.Request.Storage, b.Request.Storage
	if x == nil || y == nil {
		return x == y && a.Origin == b.Origin && len(additions) == 0
	}
	if x.Target != y.Target || len(x.Views) != len(y.Views) || !reflect.DeepEqual(x.Attachments, y.Attachments) {
		return false
	}
	extra := map[string]string{}
	for _, v := range additions {
		if extra[v.Member] != "" {
			return false
		}
		extra[v.Member] = v.View
	}
	if len(x.Members)+len(extra) != len(y.Members) || len(a.Origins)+len(extra) != len(b.Origins) {
		return false
	}
	inputs := map[string]c.Origin{}
	for _, o := range b.Origins {
		inputs[o.ID] = o
	}
	for _, o := range a.Origins {
		if inputs[o.ID] != o || extra[o.ID] != "" {
			return false
		}
	}
	members := map[string]c.MemberSpec{}
	for _, m := range y.Members {
		members[m.ID] = m
	}
	for _, m := range x.Members {
		n, ok := members[m.ID]
		if !ok || extra[m.ID] != "" {
			return false
		}
		m.Gaps, n.Gaps = nil, nil
		if !reflect.DeepEqual(m, n) {
			return false
		}
	}
	for id := range extra {
		if inputs[id].ID != id || members[id].ID != id {
			return false
		}
	}
	used := map[string]bool{}
	for _, u := range x.Views {
		i := slices.IndexFunc(y.Views, func(v c.LayerSpec) bool { return v.ID == u.ID })
		if i < 0 {
			return false
		}
		v := y.Views[i]
		if u.Kind == "md" {
			var retained []string
			for _, id := range v.Inputs {
				if owner := extra[id]; owner != "" {
					if owner != u.ID || used[id] {
						return false
					}
					used[id] = true
					continue
				}
				retained = append(retained, id)
			}
			v.Inputs = retained
		}
		if !reflect.DeepEqual(u, v) {
			return false
		}
	}
	return len(used) == len(extra)
}

func scope(a, b *job.State) ([]Addition, error) {
	x, y := a.Plan, b.Plan
	// Strip only declared pacing, publication and checkpoint suffixes in the
	// reverse of the plan builder's order. Keep discovery versions exact.
	for _, p := range []*c.PlanSpec{&x, &y} {
		for _, v := range []struct {
			enabled bool
			suffix  string
		}{
			{p.Request.Paced(), c.ReadRateVersion},
			{p.Request.Budget.CheckpointBytes > 0, c.CheckpointVersion},
			{p.Request.Jobs > 0, c.ExportVersion},
			{p.Request.JoinFragments, c.JoinVersion},
			{p.Request.PortableNames, c.PortableNamesVersion},
			{p.Request.CopyToLimit, c.CopyLimitVersion},
		} {
			if !v.enabled {
				continue
			}
			var ok bool
			p.Algorithm, ok = strings.CutSuffix(p.Algorithm, v.suffix)
			if !ok {
				return nil, c.ErrIdentity
			}
		}
	}
	if x.Algorithm != y.Algorithm || x.Schema != y.Schema || !reflect.DeepEqual(x.Filesystems, y.Filesystems) || !reflect.DeepEqual(x.Anchors, y.Anchors) || !reflect.DeepEqual(normalized(x.Request), normalized(y.Request)) {
		return nil, fmt.Errorf("%w: different selection or driver scope", c.ErrIdentity)
	}
	u, v := a.Report, b.Report
	if (u.Layout == nil) != (v.Layout == nil) || u.Layout != nil && !reflect.DeepEqual(u.Layout.Selected, v.Layout.Selected) ||
		!reflect.DeepEqual(u.Attachments, v.Attachments) || !reflect.DeepEqual(u.Images, v.Images) || !reflect.DeepEqual(u.UBI, v.UBI) ||
		len(u.LVMAssemblies) != len(v.LVMAssemblies) || len(u.Assemblies) != len(v.Assemblies) {
		return nil, c.ErrIdentity
	}
	for i, lv := range u.LVMAssemblies {
		other := v.LVMAssemblies[i]
		if lv.View != other.View || lv.ID != other.ID || lv.Length != other.Length || lv.Version == "" || lv.Version != other.Version {
			return nil, c.ErrIdentity
		}
	}
	var added []Addition
	for i, md := range u.Assemblies {
		d, e := mdSlots(md, v.Assemblies[i])
		if e != nil {
			return nil, e
		}
		added = append(added, d...)
	}
	if !compatibleMembers(x, y, added) {
		return nil, fmt.Errorf("%w: changed source or unconfirmed member", c.ErrIdentity)
	}
	return added, nil
}
