package engine

import (
	"context"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
	u "github.com/zorrozou/dre/pkg/usage"
)

// The regular full-view identity pass has already completed. Rebuild
// scope on every resume. Never persist or reuse a trusted list of runs.
func (x *run) bindFreeScan(resume bool) error {
	st := x.state
	p, s := st.Plan, &st.Report.Summary
	q := p.Request
	if !q.ScanConfirmedFree || layoutReportOnly(st) {
		if s.FreeScan != nil {
			return c.ErrCorrupt
		}
		return nil
	}
	ds, fs, _, e := x.registry.ResolveWithRules(q.Drivers, q.Rules)
	if e != nil {
		return e
	}
	names, e := driver.SelectMethods(fs, q.Methods)
	if e != nil || len(names) != 1 || !slices.Equal(names, q.Methods) || len(ds) == 0 || len(fs) != 1 || len(p.Filesystems) != 1 || fs[0].Spec != p.Filesystems[0] {
		return c.ErrIdentity
	}
	g, ok := fs[0].Driver.(u.PartitionGuard)
	if !ok || !g.OrderedCarveAllocation() || !q.FreeCarvesOnly {
		return c.ErrGrant
	}
	vol, e := catalog.Volume(x.view)
	if e != nil {
		return e
	}
	before := x.meter.ReadBytes()
	probe, e := g.Probe(x.ctx, vol)
	if e != nil {
		return e
	}
	if !probe.Matched || probe.Unsupported != "" {
		return c.ErrIdentity
	}
	bound := x.view.Descriptor().Read
	m, e := u.CollectFreeRanges(x.ctx, g, vol, probe, u.Query{Member: "data", Span: c.Span{Length: bound.Length}}, 1<<24)
	if e != nil {
		return e
	}
	if g.Spec() != p.Filesystems[0] {
		return c.ErrIdentity
	}
	info := m.Stats()
	expected := c.FreeScan{Span: bound, EvidenceSHA256: info.EvidenceSHA256, Observations: info.Observations,
		Runs: info.FreeRuns, Free: info.FreeBytes, Occupied: info.OccupiedBytes, Unknown: info.UnknownBytes,
		InitialRead: before, MapRead: x.meter.ReadBytes() - before}
	if resume {
		old := s.FreeScan
		if old == nil || !slices.Equal(x.losses, s.Gaps) {
			return c.ErrIdentity
		}
		n, e := m.Before(st.Cursor - bound.Offset)
		if e != nil {
			return e
		}
		expected.Eligible, expected.Skipped = n, st.Cursor-bound.Offset-n
		// These counters reflect previously committed work, not the reads
		// charged again on this resume (which remain in Summary.ReadBytes).
		expected.InitialRead, expected.MapRead, expected.SearchRead = old.InitialRead, old.MapRead, old.SearchRead
		if expected != *old {
			return c.ErrIdentity
		}
		if e = freeMarkers(x.ctx, st, ds, m); e != nil {
			return e
		}
	} else if s.FreeScan != nil {
		return c.ErrCorrupt
	}
	s.FreeScan = &expected
	x.free = m
	return nil
}

// Reject even a resealed checkpoint whose markers leave the recomputed
// free ranges. Literal starts can own lookahead from the next batch.
func freeMarkers(ctx context.Context, st *job.State, ds []driver.Driver, m *u.FreeRanges) error {
	w := st.Report.Summary.FreeScan.Span
	if st.Cursor == w.Offset {
		if len(st.Markers.Groups) != 0 || len(st.Markers.Gaps) != 0 {
			return c.ErrCorrupt
		}
		return nil
	}
	if len(st.Markers.Groups) != len(ds) {
		return c.ErrCorrupt
	}
	gaps := st.Report.Summary.Gaps
	i := 0
	for _, g := range gaps {
		if !w.Contains(g) {
			return c.ErrCorrupt
		}
		if g.Offset >= st.Cursor {
			break
		}
		a := c.Span{Offset: g.Offset - w.Offset, Length: min(st.Cursor, g.End()) - g.Offset}
		e := m.Walk(ctx, a, func(z c.Span) error {
			z.Offset += w.Offset
			if i >= len(st.Markers.Gaps) || st.Markers.Gaps[i] != z {
				return c.ErrCorrupt
			}
			i++
			return nil
		})
		if e != nil {
			return e
		}
	}
	if i != len(st.Markers.Gaps) {
		return c.ErrCorrupt
	}
	for i, d := range ds {
		g := &st.Markers.Groups[i]
		if !d.SupportsFreeScan() || d.Name != g.Name || len(g.Runs) != 0 {
			return c.ErrCorrupt
		}
		for j, list := range [][]int64{g.Headers, g.Footers} {
			width := max(len(d.Header), d.ProbeSize)
			if j != 0 {
				width = len(d.Footer)
			}
			for _, at := range list {
				if err := ctx.Err(); err != nil {
					return err
				}
				part := c.Span{Offset: at, Length: int64(width)}
				if !w.Contains(part) || at >= st.Cursor {
					return c.ErrCorrupt
				}
				k := sort.Search(len(gaps), func(i int) bool { return gaps[i].End() > at })
				if k < len(gaps) && gaps[k].Offset < part.End() {
					return c.ErrCorrupt
				}
				lo, a := m.Before(at - w.Offset)
				hi, b := m.Before(part.End() - w.Offset)
				if a != nil || b != nil || hi-lo != part.Length {
					return c.ErrCorrupt
				}
			}
		}
	}
	return nil
}

func (x *run) recordFreeScan() error {
	s := &x.state.Report.Summary
	if x.free == nil {
		if s.FreeScan != nil {
			return c.ErrCorrupt
		}
		return nil
	}
	if s.FreeScan == nil {
		return c.ErrCorrupt
	}
	n, e := x.free.Before(s.Scanned)
	if e != nil {
		return e
	}
	s.FreeScan.Eligible = n
	s.FreeScan.Skipped = s.Scanned - n
	s.Gaps = x.losses
	return nil
}
