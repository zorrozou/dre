package engine

import (
	"fmt"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// findVolumes reuses the streaming marker search. A marker by itself has no
// authority. Ask its driver for a size, then re-probe the narrowed view.
func (x *run) findVolumes() error {
	st := x.state
	p := st.Plan
	bound := x.view.Descriptor().Read
	_, entries, e := x.registry.Resolve(p.Request.Drivers)
	if e != nil {
		return e
	}
	if len(entries) == 0 || len(entries) != len(p.Anchors) || len(entries) != len(p.Filesystems) {
		return c.ErrGrant
	}
	needles := make([]driver.Driver, len(entries))
	for i, a := range p.Anchors {
		if entries[i].Spec != p.Filesystems[i] || a.Driver != entries[i].Spec.Name {
			return c.ErrIdentity
		}
		needles[i] = driver.Driver{Name: a.Driver, Header: string(a.Bytes)}
	}
	for st.Cursor < bound.End() {
		w := c.Span{Offset: st.Cursor, Length: min(4<<20, bound.End()-st.Cursor)}
		batch, e := carve.Batch(x.ctx, x.view, w, 131072, needles...)
		if e != nil {
			return e
		}
		for i, group := range batch.Groups {
			d := entries[i]
			locator, ok := d.Driver.(f.LocatingDriver)
			if !ok {
				return c.ErrIdentity
			}
			for _, hit := range group.Headers {
				if e = x.ctx.Err(); e != nil {
					return e
				}
				origin := hit - p.Anchors[i].Offset
				if origin < bound.Offset {
					continue
				}
				region, probe, e := catalog.LocateAt(x.ctx, locator, x.view, p.Anchors[i], origin)
				if e != nil {
					return e
				}
				if !region.Valid() {
					continue
				}
				if len(st.Report.Volumes) >= p.Request.Budget.Candidates {
					return c.ErrBudget
				}
				found := c.LocatedVolume{Driver: d.Spec, Span: region, Probe: probe}
				for _, table := range st.Report.Layout.Tables {
					if !table.Valid {
						continue
					}
					for _, part := range table.Partitions {
						if part.Declared.Offset == region.Offset && part.Declared.Contains(region) {
							found.Tables = append(found.Tables, fmt.Sprintf("%s/%d/%s/%d", table.Scheme, table.Sector, table.Role, part.Number))
						}
					}
				}
				st.Report.Volumes = append(st.Report.Volumes, found)
			}
		}
		for _, gap := range batch.Gaps {
			st.Markers.Gaps = carve.AddGap(st.Markers.Gaps, gap)
		}
		st.Cursor = w.End()
		if e = x.file.Check(); e != nil {
			return e
		}
		if e = x.save("volume-batch"); e != nil {
			return e
		}
	}
	return nil
}
