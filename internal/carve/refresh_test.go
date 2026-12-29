package carve_test

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

func TestRefreshSlices(t *testing.T) {
	const base = 33
	const size = carve.BatchBytes
	const boundary = base + size
	w := c.Span{Offset: base, Length: size*2 + 1}
	ds := []driver.Driver{{Name: "a", Header: "SIG", Offset: 33, Footer: "END"}}
	g := carve.Group{Name: "a", Headers: []int64{base, boundary - 34, boundary - 33, boundary - 1, boundary + 400}, Footers: []int64{boundary - 1, boundary}}
	gaps := []c.Span{{Offset: boundary + 202, Length: 5}, {Offset: boundary + size - 2, Length: 3}}
	m := carve.Markers{Groups: []carve.Group{g}, Gaps: gaps}
	table := bytes.Repeat([]byte{42}, 3*32)
	r, e := carve.NewRefresh(w, m, ds, table, table)
	if e != nil || !bytes.Equal(r.Mask(), []byte{7}) {
		t.Fatal(e)
	}
	mask := r.Mask()
	mask[0] = 0
	first := c.Span{Offset: base, Length: size}
	second := c.Span{Offset: boundary, Length: size}
	tail := c.Span{Offset: boundary + size, Length: 1}
	if r.Reuse(w) || !r.Reuse(first) || !r.Reuse(second) || !r.Reuse(tail) {
		t.Fatal("invalid bounds")
	}
	var active carve.Markers
	if !carve.MarkerLimit(r.Copy(&active, first, gaps, 2, ds)) || active.Count() != 0 {
		t.Fatal(active)
	}
	if e = r.Copy(&active, first, gaps, 3, ds); e != nil || !slices.Equal(active.Groups[0].Headers, g.Headers[:2]) || !slices.Equal(active.Groups[0].Footers, g.Footers[:1]) {
		t.Fatal(e, active)
	}
	if e = r.Confirm(active, first.End(), gaps, ds); e != nil {
		t.Fatal(e)
	}
	if e = r.Copy(&active, second, nil, 4, ds); !errors.Is(e, c.ErrIdentity) || active.Count() != 3 {
		t.Fatal(e, active)
	}
	if e = r.Copy(&active, second, gaps, 4, ds); e != nil || active.Count() != 7 || active.Gaps[1].Length != 2 {
		t.Fatal(e, active)
	}
	if e = r.Confirm(active, second.End(), gaps, ds); e != nil {
		t.Fatal(e)
	}
	if e = r.Copy(&active, tail, gaps, 0, ds); e != nil || !reflect.DeepEqual(active, m) {
		t.Fatal(e, active)
	}
	if e = r.Confirm(active, w.End(), gaps, ds); e != nil {
		t.Fatal(e)
	}
	active.Groups[0].Headers = slices.Clone(active.Groups[0].Headers)
	active.Groups[0].Headers[1]--
	if e = r.Confirm(active, w.End(), gaps, ds); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("stale retained marker", e)
	}
	if e = r.Confirm(m, w.End()-2, gaps, ds); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("partial checkpoint", e)
	}
}

func TestRefreshLargeMask(t *testing.T) {
	w := c.Span{Offset: 23, Length: (128 << 30) + 1}
	width, n := carve.RegionLayout(w)
	a, b := make([]byte, n*32), make([]byte, n*32)
	b[0] = 1
	b[n*32-1] = 1
	if width != 8<<20 || n != 16385 {
		t.Fatal(width, n)
	}
	g := carve.Markers{Groups: []carve.Group{{Name: "probe"}}}
	ds := []driver.Driver{{Name: "probe", Header: "A"}}
	r, err := carve.NewRefresh(w, g, ds, a, b)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		part := c.Span{Offset: w.Offset + int64(i)*carve.BatchBytes, Length: carve.BatchBytes}
		if r.Reuse(part) != (i >= 2) {
			t.Fatal(i)
		}
	}
	if r.Reuse(c.Span{Offset: w.End() - 1, Length: 1}) {
		t.Fatal("tail")
	}
	stats, err := carve.RefreshStats(w, "key", r.Mask())
	if err != nil || stats.RescannedBytes != width+1 || stats.RescannedRegions != 2 || stats.ReusedRegions != n-2 || stats.ReusedBytes+stats.RescannedBytes != w.Length {
		t.Fatal(stats, err)
	}
	bad := r.Mask()
	bad[len(bad)-1] |= 128
	for _, mask := range [][]byte{nil, bad, bad[1:], append(bad, 0)} {
		if _, err = carve.RefreshStats(w, "key", mask); !errors.Is(err, c.ErrCorrupt) {
			t.Fatal(err)
		}
	}
	if _, err = carve.NewRefresh(w, g, ds, a[:len(a)-1], b); !errors.Is(err, c.ErrCorrupt) {
		t.Fatal(err)
	}
	g.Groups[0].Headers = []int64{w.End() - 1}
	ds[0].Offset = 1
	if _, err = carve.NewRefresh(w, g, ds, a, b); !errors.Is(err, c.ErrCorrupt) {
		t.Fatal(err)
	}
}
