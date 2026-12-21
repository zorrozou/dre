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
	if q.LayoutOnly || q.FindVolumes || q.Partition != 0 || q.SectorSize != 0 || q.OuterOnly || q.Directory != "" || q.IncludeLive || q.AllowPartial || len(q.Drivers) > 0 {
		return fmt.Errorf("%w: metadata inspection does not recover or probe partitions", c.ErrGrant)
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
