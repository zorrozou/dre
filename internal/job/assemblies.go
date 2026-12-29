package job

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/lvm2"
	"github.com/zorrozou/dre/internal/layout/md"
	"github.com/zorrozou/dre/internal/policy"
)

// Match every assembly to the approved dependency order. Include
// side inputs: a valid data branch cannot vouch for a companion branch.
// This check is shared by queries, exports from saved indexes and resume.
func (st *State) validAssemblies() bool {
	p, r := &st.Plan, &st.Report
	g := p.Request.Storage
	if g == nil {
		return len(r.Assemblies) == 0 && len(r.LVMAssemblies) == 0
	}
	has := len(r.Assemblies)+len(r.LVMAssemblies) > 0
	if !has {
		for _, x := range g.Views {
			if x.Kind == "md" || x.Kind == "lvm2" {
				return false
			}
		}
		return true
	}
	if len(r.Assemblies) > 64 || len(r.LVMAssemblies) > 64 || !policy.BoundPlan(*p, c.Grant{PlanID: p.ID}) {
		return false
	}
	sizes := make(map[string]int64, len(p.Views))
	for _, v := range p.Views {
		if v.ID == "" || sizes[v.ID] != 0 || !v.Read.Valid() || v.Read.Offset != 0 {
			return false
		}
		sizes[v.ID] = v.Read.Length
	}
	mi, li := 0, 0
	for _, x := range g.Views {
		if x.Kind != "md" && x.Kind != "lvm2" {
			continue
		}
		if len(x.Inputs) == 0 || len(x.Inputs) > 256 || sizes[x.ID] <= 0 {
			return false
		}
		parents := make(map[string]int64, len(x.Inputs))
		for _, id := range x.Inputs {
			if sizes[id] <= 0 {
				return false
			}
			parents[id] = sizes[id]
		}
		if x.Kind == "md" {
			if mi >= len(r.Assemblies) {
				return false
			}
			a := &r.Assemblies[mi]
			if a.Length > sizes[x.ID] || !md.ValidAssembly(a, x, parents) {
				return false
			}
			mi++
		} else {
			if li >= len(r.LVMAssemblies) {
				return false
			}
			a := &r.LVMAssemblies[li]
			if a.Length > sizes[x.ID] || !lvm2.ValidAssembly(*a, x) || !lvm2.ValidParents(*a, parents) {
				return false
			}
			li++
		}
	}
	return mi == len(r.Assemblies) && li == len(r.LVMAssemblies)
}
