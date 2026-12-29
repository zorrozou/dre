package carve

import (
	"bytes"
	"crypto/sha256"
	"slices"
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// Refresh retains the producer's marker positions and region fingerprints
// with the current decision mask. It never holds an input handle or a delivery row.
type Refresh struct {
	bound c.Span
	width int64
	old   Markers
	mask  []byte
	prior []byte
}

func PrepareRefresh(w c.Span, old Markers, ds []driver.Driver, prior []byte) (*Refresh, error) {
	width, n := RegionLayout(w)
	if n == 0 || len(prior) != sha256.Size*n || len(ds) == 0 || len(ds) != len(old.Groups) {
		return nil, c.ErrCorrupt
	}
	for i, d := range ds {
		g := old.Groups[i]
		// Positions are sorted and range-checked by the producer loader.
		// A displaced start must own a literal inside the same grant.
		if d.Blocks != nil || d.Offset < 0 || g.Name != d.Name || len(g.Runs) != 0 ||
			len(g.Headers) > 0 && (g.Headers[0] < w.Offset || g.Headers[len(g.Headers)-1] >= w.End()-d.Offset) ||
			len(g.Footers) > 0 && (g.Footers[0] < w.Offset || g.Footers[len(g.Footers)-1] >= w.End()) {
			return nil, c.ErrCorrupt
		}
	}
	return &Refresh{bound: w, width: width, old: old, prior: prior, mask: make([]byte, (n+7)/8)}, nil
}

func (r *Refresh) match(i int, current []byte) bool {
	start := i * sha256.Size
	if bytes.Equal(current[start:start+sha256.Size], r.prior[start:start+sha256.Size]) {
		r.mask[i/8] |= 1 << uint(i%8)
		return true
	}
	return false
}

func (r *Refresh) Match(current []byte) error {
	if len(current) != len(r.prior) {
		return c.ErrCorrupt
	}
	clear(r.mask)
	for i := range len(current) / sha256.Size {
		r.match(i, current)
	}
	return nil
}

func NewRefresh(w c.Span, old Markers, ds []driver.Driver, prior, current []byte) (*Refresh, error) {
	r, e := PrepareRefresh(w, old, ds, prior)
	if e != nil {
		return nil, e
	}
	if e = r.Match(current); e != nil {
		return nil, e
	}
	return r, nil
}

func (r *Refresh) Mask() []byte {
	if r == nil {
		return nil
	}
	return slices.Clone(r.mask)
}

// RefreshStats is also used by offline readers. Quantities are logical
// discovery bytes including gaps, never a claim of saved device traffic.
func RefreshStats(w c.Span, key string, mask []byte) (c.IndexRefresh, error) {
	size, n := RegionLayout(w)
	var info c.IndexRefresh
	if n == 0 || key == "" || len(mask) != (n+7)/8 || n%8 != 0 && mask[len(mask)-1]>>uint(n%8) != 0 {
		return info, c.ErrCorrupt
	}
	info.SourceIndex = key
	for i := range n {
		if mask[i/8]&(1<<uint(i%8)) != 0 {
			info.ReusedRegions++
			info.ReusedBytes += min(size, w.Length-int64(i)*size)
		}
	}
	info.RescannedRegions = n - info.ReusedRegions
	info.RescannedBytes = w.Length - info.ReusedBytes
	return info, nil
}

func (r *Refresh) Reuse(w c.Span) bool {
	if r == nil || !r.bound.Contains(w) {
		return false
	}
	i := (w.Offset - r.bound.Offset) / r.width
	return i == (w.End()-1-r.bound.Offset)/r.width && r.mask[i/8]&(1<<uint(i%8)) != 0
}

func markerSlice(a []int64, w c.Span, delta int64) []int64 {
	i, _ := slices.BinarySearch(a, w.Offset-delta)
	j, _ := slices.BinarySearch(a, w.End()-delta)
	// Any append to the new job must detach from this immutable slice.
	return a[i:j:j]
}

func gapSlice(gaps []c.Span, w c.Span) []c.Span {
	var out []c.Span
	start := sort.Search(len(gaps), func(i int) bool { return gaps[i].End() > w.Offset })
	for _, g := range gaps[start:] {
		if g.Offset >= w.End() {
			break
		}
		lo, hi := max(w.Offset, g.Offset), min(w.End(), g.End())
		out = append(out, c.Span{Offset: lo, Length: hi - lo})
	}
	return out
}

// A literal in this batch can belong to a file starting in an earlier
// batch. Footers and gaps use their own addresses.
func (r *Refresh) Copy(m *Markers, w c.Span, gaps []c.Span, remaining int, ds []driver.Driver) error {
	if !r.Reuse(w) || len(ds) != len(r.old.Groups) {
		return c.ErrCorrupt
	}
	n := Markers{Groups: make([]Group, len(ds)), Gaps: gapSlice(gaps, w)}
	if !slices.Equal(n.Gaps, gapSlice(r.old.Gaps, w)) {
		return c.ErrIdentity
	}
	for i, d := range ds {
		g := r.old.Groups[i]
		if d.Name != g.Name || d.Offset < 0 {
			return c.ErrCorrupt
		}
		n.Groups[i] = Group{Name: g.Name, Headers: markerSlice(g.Headers, w, d.Offset), Footers: markerSlice(g.Footers, w, 0)}
	}
	if n.Count() > remaining {
		return markerLimit
	}
	return m.Merge(n)
}

// Confirm the exact retained prefix on resume. Regions which needed a
// new search belong to this job's normal discovery checkpoints.
func (r *Refresh) Confirm(m Markers, cur int64, gaps []c.Span, ds []driver.Driver) error {
	if cur < r.bound.Offset || cur > r.bound.End() || len(ds) != len(r.old.Groups) {
		return c.ErrCorrupt
	}
	if cur == r.bound.Offset {
		if len(m.Groups) != 0 || len(m.Gaps) != 0 {
			return c.ErrCorrupt
		}
		return nil
	}
	if len(m.Groups) != len(ds) || cur != r.bound.End() && (cur-r.bound.Offset)%BatchBytes != 0 {
		return c.ErrCorrupt
	}
	prefix := c.Span{Offset: r.bound.Offset, Length: cur - r.bound.Offset}
	if !m.MatchGaps(gaps, r.bound, prefix) {
		return c.ErrIdentity
	}
	for i, d := range ds {
		g := m.Groups[i]
		if g.Name != d.Name || len(g.Runs) != 0 || len(g.Headers) > 0 && g.Headers[len(g.Headers)-1] >= cur-d.Offset {
			return c.ErrCorrupt
		}
	}
	for at := r.bound.Offset; at < cur; {
		w := c.Span{Offset: at, Length: min(cur-at, r.width)}
		at = w.End()
		if !r.Reuse(w) {
			continue
		}
		if !slices.Equal(gapSlice(gaps, w), gapSlice(r.old.Gaps, w)) {
			return c.ErrIdentity
		}
		for i, d := range ds {
			a, b := m.Groups[i], r.old.Groups[i]
			if !slices.Equal(markerSlice(a.Headers, w, d.Offset), markerSlice(b.Headers, w, d.Offset)) ||
				!slices.Equal(markerSlice(a.Footers, w, 0), markerSlice(b.Footers, w, 0)) {
				return c.ErrCorrupt
			}
		}
	}
	return nil
}
