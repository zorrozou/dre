package engine

import (
	"context"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Exclusions use full candidate regions in a rebased data member.
// Return the first obstruction at the same boundaries as Inspect, without
// retaining one source string and index edge pair per allocation record.
func (m *carveMask) current(ctx context.Context, d u.Provider, vol f.Volume, p f.Probe, area c.Span, items []c.Candidate) (bool, error) {
	q := u.Query{Member: "data", Span: area}
	_, guard := d.(u.CarveGuard)
	g, ordered := d.(u.OrderedAllocation)
	if m.orderedFiles {
		g, ordered = u.ForFreeScan(d, 0)
	}
	if m.orderedFiles && (guard || !ordered) {
		return false, c.ErrIdentity
	}
	if m.orderedFiles || guard && ordered && g.OrderedCarveAllocation() {
		targets := make([]f.Span, 0, len(items))
		for i := range items {
			a := &items[i]
			// Mapped objects use file-relative offsets. They are never
			// targets for carving, but claimMap still checks their runs.
			if a.File != nil && m.orderedFiles {
				continue
			}
			if a.File != nil || a.ViewID != m.view.ID || !m.view.Read.Contains(a.Region) {
				return false, c.ErrCorrupt
			}
			w := a.Region
			w.Offset -= m.view.Read.Offset
			targets = append(targets, w)
		}
		part, err := u.CheckOrderedCarves(ctx, g, vol, p, q, targets, 1<<24)
		if err != nil {
			return false, err
		}
		if g.Spec() != m.driver {
			return false, c.ErrIdentity
		}
		for _, r := range part.FirstBlocks {
			w := r.Span
			w.Offset += m.view.Read.Offset
			m.blocked = append(m.blocked, c.CarveSpace{Driver: m.driver, State: string(r.Allocation), Blocker: w})
		}
		return part.FreeBytes > 0, ctx.Err()
	}
	checked, err := u.Inspect(ctx, d, vol, q, false, 1<<16)
	if err != nil {
		return false, err
	}
	if checked.Driver != m.driver || checked.Probe != p || checked.Span != area {
		return false, c.ErrIdentity
	}
	if err = m.allocation(area, checked.Segments); err != nil {
		return false, err
	}
	return checked.Free > 0, ctx.Err()
}
