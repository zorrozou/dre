// Package carve discovers candidate markers without requiring a filesystem.
package carve

import (
	"context"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/validate"
	u "github.com/zorrozou/dre/pkg/usage"
	"slices"
	"sync/atomic"
)

type Group struct {
	Name    string  `json:"name"`
	Headers []int64 `json:"headers,omitempty"`
	Footers []int64 `json:"footers,omitempty"`
	Runs    []Run   `json:"runs,omitempty"`
	join    bool    // only between discovery of a batch and its immediate merge
}
type Markers struct {
	Groups []Group  `json:"groups,omitempty"`
	Gaps   []c.Span `json:"gaps,omitempty"`
}

func (m Markers) Count() int {
	total := 0
	for _, g := range m.Groups {
		total += len(g.Headers) + len(g.Footers)
	}
	return total
}
func (m Markers) Headers() int {
	n := 0
	for _, g := range m.Groups {
		n += len(g.Headers)
	}
	return n
}

// At walks a stable driver order, then increasing offsets within a driver.
func (m Markers) At(i int) (int, int64, error) {
	if i < 0 {
		return 0, 0, c.ErrCorrupt
	}
	for j, g := range m.Groups {
		if i < len(g.Headers) {
			return j, g.Headers[i], nil
		}
		i -= len(g.Headers)
	}
	return 0, 0, c.ErrCorrupt
}
func (m *Markers) Merge(other Markers) error {
	if len(m.Groups) == 0 {
		m.Groups = other.Groups
	} else {
		if len(m.Groups) != len(other.Groups) {
			return c.ErrCorrupt
		}
		for i, g := range other.Groups {
			if m.Groups[i].Name != g.Name {
				return c.ErrCorrupt
			}
			if e := m.Groups[i].appendGroup(g); e != nil {
				return e
			}
		}
	}
	for _, g := range other.Gaps {
		m.Gaps = AddGap(m.Gaps, g)
	}
	return nil
}

// Batch owns markers by the first literal byte, even for a signature
// displaced from its file start. Shared lookahead never crosses the grant.
// A driver with a shorter signature may match in both halves of a seam.
// Record only true crossings there, then inspect the new piece separately.
func Batch(ctx context.Context, v content.View, w c.Span, remaining int, selected ...driver.Driver) (Markers, error) {
	return batch(ctx, v, w, remaining, c.Request{MaxRecord: 256 << 20}, nil, nil, nil, selected...)
}

// Extend is a checkpointable scan. Charge a continuation that touches the
// preceding batch only once, even when the marker budget is exhausted.
func (m *Markers) Extend(ctx context.Context, v content.View, w c.Span, remaining int, q c.Request, selected ...driver.Driver) error {
	if q.ScanConfirmedFree {
		return c.ErrGrant
	}
	if q.ScanShards < 0 || q.ScanShards > c.MaxScanShards || q.ScanWorkers < 0 || q.ScanWorkers > c.MaxScanWorkers {
		return c.ErrRange
	}
	var next Markers
	var err error
	if n := readParallelism(w, q, selected); n > 1 {
		next, err = readParts(ctx, v, w, remaining, n, q, selected)
	} else {
		next, err = batch(ctx, v, w, remaining, q, m.Groups, nil, nil, selected...)
	}
	if err != nil {
		return err
	}
	return m.Merge(next)
}

func batch(ctx context.Context, v content.View, w c.Span, remaining int, q c.Request, prior []Group, part *scanPart, allowance *atomic.Int64, selected ...driver.Driver) (Markers, error) {
	if q.ScanConfirmedFree {
		return Markers{}, c.ErrGrant
	}
	return batchWithRanges(ctx, v, w, remaining, q, prior, part, allowance, nil, selected...)
}

func batchWithRanges(ctx context.Context, v content.View, w c.Span, remaining int, q c.Request, prior []Group, part *scanPart, allowance *atomic.Int64, free *u.FreeRanges, selected ...driver.Driver) (Markers, error) {
	if (free != nil) != q.ScanConfirmedFree {
		return Markers{}, c.ErrGrant
	}
	var m Markers
	var readers []*validate.Blocks
	bound := v.Descriptor().Read
	if !bound.Contains(w) {
		return m, c.ErrRange
	}
	if len(selected) == 0 {
		return m, c.ErrGrant
	}
	budget := markerBudget{local: &remaining, shared: allowance}
	var needles []needle
	m.Groups = make([]Group, len(selected))
	halo := 0
	for i, d := range selected {
		g := &m.Groups[i]
		g.Name = d.Name
		if d.Blocks != nil {
			if d.Header != "" || d.Footer != "" || d.Check != nil || d.Prepare != nil || d.Accept != nil || len(d.Alternatives) != 0 ||
				d.ProbeSize != 0 || d.ProbeMin != 0 || d.Offset != 0 {
				return m, c.ErrCorrupt
			}
			grid, e := d.Blocks(q)
			if e != nil {
				return m, e
			}
			var prev Group
			if i < len(prior) {
				prev = prior[i]
			}
			reader, e := blocks(ctx, grid, bound, w, g, prev, &remaining)
			if e != nil {
				return m, e
			}
			readers = append(readers, reader)
			continue
		}
		if len(d.Header) == 0 || len(d.Header) > maxLiteral || len(d.Footer) > maxLiteral {
			return m, c.ErrCorrupt
		}
		width := len(d.Header)
		if d.Offset < 0 || d.Offset > 16<<20 || (d.ProbeSize != 0 || d.Accept != nil) && (d.Accept == nil || d.ProbeSize < width || d.ProbeSize > maxLiteral) {
			return m, c.ErrCorrupt
		}
		if d.ProbeSize != 0 {
			width = d.ProbeSize
		}
		if d.ProbeMin != 0 && (d.ProbeMin < len(d.Header) || d.ProbeMin >= width || d.Accept == nil) {
			return m, c.ErrCorrupt
		}
		needles = append(needles, needle{[]byte(d.Header), width, d.ProbeMin, d.Offset, d.Accept, &g.Headers})
		if len(d.Alternatives) > 31 {
			return m, c.ErrCorrupt
		}
		for j, h := range d.Alternatives {
			if len(h) != len(d.Header) || h == d.Header || slices.Contains(d.Alternatives[:j], h) {
				return m, c.ErrCorrupt
			}
			needles = append(needles, needle{[]byte(h), width, d.ProbeMin, d.Offset, d.Accept, &g.Headers})
		}
		if d.Footer != "" {
			needles = append(needles, needle{[]byte(d.Footer), len(d.Footer), 0, 0, nil, &g.Footers})
		}
		halo = max(halo, width-1, len(d.Footer)-1)
	}
	scan := w
	scan.Length += min(int64(halo), bound.End()-w.End())
	tail := make([]byte, halo)
	seam := make([]byte, 2*halo)
	size := 0
	emit := budget.save
	search := func(nd needle, b []byte, base, split int64, partial bool) error {
		return nd.search(ctx, b, base, bound.Offset, w.End(), split, partial, emit)
	}
	// Only an actual gap or the end of the authorized view can shorten a
	// variable probe. A read window or batch boundary must never do so.
	finish := func(end int64) error {
		for _, nd := range needles {
			if nd.minimum == 0 || size < nd.minimum {
				continue
			}
			n := min(size, nd.width-1)
			if err := search(nd, tail[size-n:size], end-int64(n), -1, true); err != nil {
				return err
			}
		}
		return nil
	}
	visit := func(p content.Piece) error {
		for _, reader := range readers {
			if e := reader.Push(p); e != nil {
				return e
			}
		}
		if len(p.Bytes) == 0 {
			if e := finish(p.Offset); e != nil {
				return e
			}
			size = 0
			if p.Offset < w.End() {
				m.Gaps = AddGap(m.Gaps, c.Span{Offset: p.Offset, Length: min(w.End(), p.End()) - p.Offset})
			}
			return nil
		}
		n := copy(seam, tail[:size])
		n += copy(seam[n:], p.Bytes[:min(halo, len(p.Bytes))])
		for _, nd := range needles {
			if err := search(nd, seam[:n], p.Offset-int64(size), p.Offset, false); err != nil {
				return err
			}
		}
		if err := searchPiece(ctx, p, needles, bound.Offset, w.End(), halo, q.ScanWorkers, budget); err != nil {
			return err
		}
		if len(p.Bytes) >= halo {
			size = copy(tail, p.Bytes[len(p.Bytes)-halo:])
		} else {
			size = copy(tail, seam[max(0, n-halo):n])
		}
		return nil
	}
	var err error
	if free != nil {
		err = readFree(ctx, v, scan, free, func() { size = 0 }, visit)
	} else {
		err = part.read(ctx, v, scan, halo, visit)
	}
	if err != nil {
		return Markers{}, err
	}
	for _, reader := range readers {
		if err = reader.Finish(); err != nil {
			return Markers{}, err
		}
	}
	if err = finish(scan.End()); err != nil {
		return Markers{}, err
	}
	// Several literals may hit the same read window in a different
	// order from registration. Keep resume and delivery order stable.
	for i, d := range selected {
		if len(d.Alternatives) > 0 {
			slices.Sort(m.Groups[i].Headers)
		}
	}
	return m, nil
}

func AddGap(dst []c.Span, s c.Span) []c.Span {
	if len(dst) > 0 && dst[len(dst)-1].End() == s.Offset {
		dst[len(dst)-1].Length += s.Length
		return dst
	}
	return append(dst, s)
}

// MatchGaps compares the authorized loss map with the part observed
// during discovery. Reads limited to a block range may cut a gap in two.
func (m Markers) MatchGaps(gaps []c.Span, full, covered c.Span) bool {
	if !full.Contains(covered) {
		return false
	}
	at, last := 0, full.Offset
	for i, g := range gaps {
		if !full.Contains(g) || g.Offset < last || i > 0 && g.Offset == last {
			return false
		}
		last = g.End()
		lo, hi := max(g.Offset, covered.Offset), min(g.End(), covered.End())
		if lo >= hi {
			continue
		}
		if at >= len(m.Gaps) || m.Gaps[at] != (c.Span{Offset: lo, Length: hi - lo}) {
			return false
		}
		at++
	}
	return at == len(m.Gaps)
}
