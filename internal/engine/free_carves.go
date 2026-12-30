package engine

import (
	"context"
	"sort"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// The allocation table and object runs address the rebased data member.
// Do not compare candidate backing-device offsets (which can be on a
// different member, after striping or reconstruction) to these addresses.
type carveMask struct {
	view    c.ViewDescriptor
	driver  c.DriverSpec
	blocked []c.CarveSpace
	claims  []c.Span
}

func (m *carveMask) allocation(area c.Span, segments []c.AllocationSegment) error {
	cursor := area.Offset
	for _, s := range segments {
		if !area.Contains(s.Span) || s.Offset != cursor {
			return c.ErrCorrupt
		}
		cursor = s.End()
		k := s.Allocation
		if s.Unconfirmed || s.Unordered {
			k = u.Unknown
		}
		if k != u.Free {
			w := s.Span
			w.Offset += m.view.Read.Offset
			m.blocked = append(m.blocked, c.CarveSpace{Driver: m.driver, State: string(k), Blocker: w})
		}
	}
	if cursor != area.End() {
		return c.ErrCorrupt
	}
	return nil
}

// Keep the entire allocation unit containing an identified file tail.
// A deleted extent may already be free in the current allocation table.
func (m *carveMask) claim(member string, offset, length, block, origin int64) error {
	if block <= 0 || origin < 0 {
		return c.ErrCorrupt
	}
	size := m.view.Read.Length
	if member != "data" || offset < origin || !(c.Span{Length: size}).Contains(c.Span{Offset: offset, Length: length}) {
		return c.ErrCorrupt
	}
	first := offset - (offset-origin)%block
	end := offset + length
	if rem := (end - origin) % block; rem != 0 {
		end += min(size-end, block-rem)
	}
	if len(m.claims) >= 1<<20 {
		return c.ErrBudget
	}
	m.claims = append(m.claims, c.Span{Offset: first + m.view.Read.Offset, Length: end - first})
	return nil
}
func (m *carveMask) mapped(ctx context.Context, objects []c.Object, block, origin int64) error {
	if block <= 0 {
		return c.ErrCorrupt
	}
	add := func(member string, offset, length int64) error {
		return m.claim(member, offset, length, block, origin)
	}
	for i := range objects {
		if e := ctx.Err(); e != nil {
			return e
		}
		obj := &objects[i]
		for _, r := range obj.Runs {
			if r.Unit != nil {
				for _, part := range r.Unit.Inputs {
					if e := add(part.Member, part.Physical, part.Length); e != nil {
						return e
					}
				}
			} else if r.State == c.Data {
				if e := add(r.Member, r.Physical, r.Length); e != nil {
					return e
				}
			}
		}
	}
	return ctx.Err()
}

// Reopen for mapping evidence, independent of report filters and cursors.
// The other pass can omit live files, suppress duplicate fragments or resume
// after a checkpoint. These claims must not depend on the selected output.
func (m *carveMask) claimMap(ctx context.Context, d u.Provider, v f.Volume, p f.Probe) error {
	var origin int64
	if grid, ok := d.(u.AllocationOrigin); ok {
		var e error
		origin, e = grid.AllocationOrigin(ctx, v, p)
		if e != nil {
			return e
		}
	}
	if origin < 0 || origin >= m.view.Read.Length {
		return c.ErrCorrupt
	}
	scanner, e := d.Open(ctx, v, p)
	if e != nil {
		return e
	}
	if scanner == nil {
		return c.ErrCorrupt
	}
	guard, only := d.(u.CarveGuard)
	if only {
		var failed error
		e = guard.CarveClaims(ctx, scanner, func(w f.Span) error {
			if failed == nil {
				failed = ctx.Err()
			}
			if failed == nil {
				failed = m.claim("data", w.Offset, w.Length, p.BlockSize, origin)
			}
			return failed
		})
		if failed != nil {
			return failed
		}
		if e != nil {
			return e
		}
	}
	var cursor uint64
	for count := 0; count < 1<<20; count++ {
		if e = ctx.Err(); e != nil {
			return e
		}
		batch, e := scanner.Next(ctx, cursor, 128)
		if e != nil {
			return e
		}
		batch, e = catalog.CopyBatch(p, cursor, 128, batch)
		if e != nil {
			return e
		}
		if len(batch.Issues) > 0 || only && len(batch.Objects) != 0 {
			return c.ErrIdentity
		}
		if e = m.mapped(ctx, batch.Objects, p.BlockSize, origin); e != nil {
			return e
		}
		if batch.Done {
			return m.mergeClaims(ctx)
		}
		cursor = batch.Next
	}
	return c.ErrBudget
}

func (m *carveMask) mergeClaims(ctx context.Context) error {
	sort.Slice(m.claims, func(i, j int) bool { return m.claims[i].Offset < m.claims[j].Offset })
	n := 0
	for _, w := range m.claims {
		if n > 0 && w.Offset <= m.claims[n-1].End() {
			a := &m.claims[n-1]
			a.Length = max(a.End(), w.End()) - a.Offset
			continue
		}
		m.claims[n] = w
		n++
	}
	m.claims = m.claims[:n]
	return ctx.Err()
}

func (m *carveMask) assess(w c.Span) c.CarveSpace {
	r := c.CarveSpace{Driver: m.driver, State: "free"}
	// Both lists are disjoint within themselves. At equal starts prefer
	// allocation evidence, which also covers unlisted live files and metadata.
	i := sort.Search(len(m.blocked), func(i int) bool { return m.blocked[i].Blocker.End() > w.Offset })
	if i < len(m.blocked) && m.blocked[i].Blocker.Offset < w.End() {
		r = m.blocked[i]
	}
	j := sort.Search(len(m.claims), func(i int) bool { return m.claims[i].End() > w.Offset })
	if j < len(m.claims) && m.claims[j].Offset < w.End() && (r.State == "free" || max(m.claims[j].Offset, w.Offset) < max(r.Blocker.Offset, w.Offset)) {
		r.State = "claimed"
		r.Blocker = m.claims[j]
	}
	if r.State != "free" {
		start := max(w.Offset, r.Blocker.Offset)
		r.Blocker = c.Span{Offset: start, Length: min(w.End(), r.Blocker.End()) - start}
	}
	return r
}

func (x *run) carveSpace(fs []driver.Filesystem, verify bool) error {
	st := x.state
	report := &st.Report
	enabled := st.Plan.Request.FreeCarvesOnly
	guard := false
	if len(fs) == 1 {
		_, guard = fs[0].Driver.(u.CarveGuard)
		if guard && (!enabled || len(report.Filesystems) != 1 || report.Filesystems[0].Objects != 0 || report.Filesystems[0].Replay != nil) {
			return c.ErrCorrupt
		}
	}
	view := x.view.Descriptor()
	start, end := view.Read.End(), view.Read.Offset
	for i := range report.Candidates {
		a := &report.Candidates[i]
		if guard && a.File != nil {
			return c.ErrCorrupt
		}
		if !enabled || a.File != nil {
			if a.CarveSpace != nil {
				return c.ErrCorrupt
			}
			continue
		}
		if a.ViewID != view.ID || !view.Read.Contains(a.Region) {
			return c.ErrCorrupt
		}
		start = min(start, a.Region.Offset)
		end = max(end, a.Region.End())
	}
	if start >= end {
		return nil
	}
	if len(fs) != 1 || len(report.Filesystems) != 1 || report.Filesystems[0].Driver != fs[0].Spec {
		return c.ErrIdentity
	}
	p := report.Filesystems[0]
	d, ok := fs[0].Driver.(u.Provider)
	if !ok {
		return c.ErrIdentity
	}
	m := carveMask{view: view, driver: p.Driver}
	full := c.Span{Offset: start, Length: end - start}
	if p.Status != "completed" || !p.Probe.Matched || p.Probe.Unsupported != "" || p.Probe.BlockSize <= 0 {
		m.blocked = []c.CarveSpace{{Driver: p.Driver, State: "unknown", Blocker: full}}
	} else {
		vol, e := catalog.Volume(x.view)
		if e != nil {
			return e
		}
		area := c.Span{Offset: start - view.Read.Offset, Length: full.Length}
		checked, e := u.Inspect(x.ctx, d, vol, u.Query{Member: "data", Span: area}, false, 1<<16)
		if e != nil {
			return e
		}
		if checked.Driver != p.Driver || checked.Probe != p.Probe || checked.Span != area {
			return c.ErrIdentity
		}
		if e = m.allocation(area, checked.Segments); e != nil {
			return e
		}
		if checked.Free > 0 {
			if e = m.claimMap(x.ctx, d, vol, p.Probe); e != nil {
				return e
			}
		}
	}
	// A resume recomputes both sets from the same authorized source and the
	// completed scan. Never upgrade a prior directory, digest or grade decision.
	for i := range report.Candidates {
		if e := x.ctx.Err(); e != nil {
			return e
		}
		a := &report.Candidates[i]
		if a.File != nil {
			continue
		}
		want := m.assess(a.Region)
		if verify {
			if a.CarveSpace == nil || *a.CarveSpace != want || want.State != "free" && a.Disposition != "withheld" {
				return c.ErrCorrupt
			}
		} else {
			a.CarveSpace = &want
			if want.State != "free" && a.Disposition != "withheld" {
				a.Disposition = "withheld"
				report.Summary.Withheld++
			}
		}
	}
	return nil
}
