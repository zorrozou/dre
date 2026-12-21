package engine

import (
	"fmt"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/content"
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
			locator, ok := d.Driver.(f.Locator)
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
				suffix, e := volumeSlice(x.view, c.Span{Offset: origin, Length: bound.End() - origin})
				if e != nil {
					return e
				}
				size, e := locator.Locate(x.ctx, suffix)
				if e != nil {
					return e
				}
				if size == 0 {
					continue
				}
				region := c.Span{Offset: origin, Length: size}
				if !bound.Contains(region) {
					return c.ErrRange
				}
				exact, e := volumeSlice(x.view, region)
				if e != nil {
					return e
				}
				probe, e := d.Driver.Probe(x.ctx, exact)
				if e != nil {
					return e
				}
				if !probe.Matched || probe.Unsupported != "" {
					continue
				}
				if probe.BlockSize <= 0 || probe.VolumeID == "" || !f.ValidText(probe.VolumeID, 1024) || !f.ValidText(probe.Reason, 2048) {
					return c.ErrCorrupt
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
func volumeSlice(v content.View, w c.Span) (f.Volume, error) {
	sub, e := f.Slice(v, fmt.Sprintf("volume-%x-%x", w.Offset, w.Length), w)
	if e != nil {
		return f.Volume{}, e
	}
	return catalog.Volume(sub)
}
