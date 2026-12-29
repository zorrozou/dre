package policy

import (
	"fmt"
	"slices"
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
)

// An inspection can take a members-only manifest. Choose a deterministic
// readable root for the job envelope. It gives no preference to that member
// when interpreting disk roles or event counters.
func inventoryRequest(q *c.Request) error {
	if q.LayoutOnly || q.FindVolumes || q.Partition != 0 || q.SectorSize != 0 && !q.MemberPartitions || q.OuterOnly || q.Directory != "" || q.IncludeLive || q.AllowPartial || len(q.Drivers) > 0 {
		return fmt.Errorf("%w: member inspection does not recover, select one partition or accept a sector size without discovery", c.ErrGrant)
	}
	if q.Storage == nil || q.Storage.Target != "" {
		return nil
	}
	g := *q.Storage
	if len(g.Views) != 0 || len(g.Attachments) != 0 || len(g.Members) == 0 || len(g.Members) > 256 || q.Read != (c.Span{}) || len(q.Gaps) > 0 {
		return fmt.Errorf("%w: use a members-only manifest with individual grants, or name the primary target", c.ErrGrant)
	}
	g.Members = slices.Clone(g.Members)
	sort.Slice(g.Members, func(i, j int) bool { return g.Members[i].ID < g.Members[j].ID })
	for i, m := range g.Members {
		if g.Target == "" && m.MissingBytes == 0 {
			g.Target = m.ID
			continue
		}
		g.Attachments = append(g.Attachments, c.Binding{ID: fmt.Sprintf("component-%03d", i), Role: "component", View: m.ID})
	}
	q.Storage = &g
	return nil
}

// Bind direct device members to their observed logical sector. A virtual
// disk on another storage layer can have a different sector geometry.
func memberSectors(q *c.Request, origins []c.Origin) error {
	if !q.MemberPartitions || q.Storage == nil {
		return nil
	}
	direct := map[string]bool{q.Storage.Target: true}
	for _, b := range q.Storage.Attachments {
		direct[b.View] = true
	}
	for _, o := range origins {
		if !direct[o.ID] || o.Block.Logical == 0 {
			continue
		}
		if q.SectorSize != 0 && q.SectorSize != o.Block.Logical {
			return fmt.Errorf("%w: conflicting member sector sizes", c.ErrGrant)
		}
		q.SectorSize = o.Block.Logical
	}
	return nil
}
