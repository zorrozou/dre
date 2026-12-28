package driver

import (
	"fmt"
	"strings"
	"unicode"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// BindCurrent binds a second driver as a witness, not as an additional
// enumeration. Only the old method can emit objects. The pinned descriptor
// is part of plan and index identity even if both formats share a name.
func (r Registry) BindCurrent(systems []Filesystem, q c.Request) (*f.Spec, error) {
	present := q.PriorVolume != "" || q.CurrentDriver != ""
	var selected u.Reformatted
	for _, s := range systems {
		if d, ok := s.Driver.(u.Reformatted); ok {
			selected = d
		}
	}
	if !present && selected == nil {
		return nil, nil
	}
	if selected == nil || len(systems) != 1 || len(q.Drivers) != 1 || len(q.Methods) != 1 || q.CurrentDriver == "" || q.PriorVolume == "" ||
		q.IncludeLive || q.PriorBlockSize != 0 || q.PriorChain != nil || q.ProbeBackups || len(q.ProbeBlockSizes) != 0 || q.FindVolumes || q.LayoutOnly || q.InspectMD || q.InspectLVM || q.InspectAllocation.Valid() ||
		!f.ValidText(q.PriorVolume, 256) || strings.TrimSpace(q.PriorVolume) != q.PriorVolume || strings.IndexFunc(q.PriorVolume, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("%w: select one previous filesystem, recovery method, prior volume ID and current allocation driver", c.ErrGrant)
	}
	formats, entries, e := r.Resolve([]string{q.CurrentDriver})
	if e != nil {
		return nil, e
	}
	if len(formats) != 0 || len(entries) != 1 {
		return nil, c.ErrGrant
	}
	current, ok := entries[0].Driver.(u.Historian)
	if !ok {
		return nil, fmt.Errorf("%w: current filesystem does not provide allocation history", c.ErrGrant)
	}
	slot := f.Slot{ID: "data", Role: "data", Size: q.Read.Length}
	if scope, ok := current.(u.MemberScope); ok && !scope.AcceptAllocation(slot) {
		return nil, c.ErrGrant
	}
	if layout, ok := current.(f.MultiDevice); ok {
		if e := layout.ValidateMembers([]f.Slot{slot}); e != nil {
			return nil, e
		}
	}
	d, e := selected.WithCurrentVolume(q.PriorVolume, current)
	if e != nil {
		return nil, e
	}
	if d == nil || d.Spec() != systems[0].Spec || current.Spec() != entries[0].Spec {
		return nil, c.ErrIdentity
	}
	_, before := selected.(f.MultiDevice)
	_, after := d.(f.MultiDevice)
	if before != after {
		return nil, c.ErrIdentity
	}
	systems[0].Driver = d
	descriptor := entries[0].Spec
	return &descriptor, nil
}
