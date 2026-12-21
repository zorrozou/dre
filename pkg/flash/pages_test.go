package flash_test

import (
	"bytes"
	"context"
	"math"
	"slices"
	"testing"

	m "github.com/zorrozou/dre/pkg/flash"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

func reader(t *testing.T, id string, data []byte, gaps ...f.Span) f.View {
	t.Helper()
	v, e := f.ReaderView(id, "snapshot", bytes.NewReader(data), int64(len(data)), gaps)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestPhysical(t *testing.T) {
	src := reader(t, "raw", []byte("abcdAAefghBBijklCCmnopDDqrstEEuvwxFFyz12GG3456HH"), f.Span{Offset: 10, Length: 1})
	notes := []m.Mark{
		{Area: m.Main, Index: 0, Condition: m.Corrected, Source: "corrected before export"},
		{Area: m.Main, Index: 2, Condition: m.Uncorrectable, Source: "uncorrectable 2"},
		{Area: m.Spare, Index: 3, Condition: m.Uncorrectable, Source: "bad tag"},
		{Area: m.Block, Index: 2, Condition: m.Bad, Source: "bad block list"},
		{Area: m.Main, Index: 4, Condition: m.Verified, Source: "valid ECC"},
	}
	p, e := m.NewPages("main", m.Geometry{PageSize: 4, SpareSize: 2, PagesPerBlock: 2}, src, nil, notes)
	if e != nil {
		t.Fatal(e)
	}
	slices.Reverse(notes)
	q, e := m.NewPages("main", p.Geometry(), src, nil, notes)
	if e != nil || q.Descriptor().Version != p.Descriptor().Version {
		t.Fatal(e)
	}
	clear(notes)
	ctx := t.Context()
	for i, w := range []struct{ data, tags string }{{"abcd", "AA"}, {"efgh", ""}, {"", "CC"}, {"mnop", ""}, {"", "EE"}, {"", "FF"}, {"yz12", "GG"}, {"3456", "HH"}} {
		page, e := p.ReadPage(ctx, int64(i))
		if e != nil || string(page.Data) != w.data || string(page.Tags) != w.tags || int(page.Block) != i/2 || int(page.InBlock) != i%2 || int(page.Main.Span.Offset) != i*6 {
			t.Fatal(page, e)
		}
		if i == 4 && (page.BlockMark.Condition != m.Bad || page.Main.Mark.Condition != m.Verified) {
			t.Fatal(page)
		}
	}
	tags, e := p.SpareView()
	if e != nil {
		t.Fatal(e)
	}
	a, e := layout.Trace(ctx, tags, f.Span{Length: 16})
	if e != nil || a.Missing != 7 || a.Direct != 9 {
		t.Fatal(a, e)
	}
	a, e = layout.Trace(ctx, p, f.Span{Length: 32})
	if e != nil || a.Direct != 20 || a.Missing != 12 || a.Evidence[0].Mapping.Condition != m.Corrected || a.Evidence[0].Mapping.Observation != "corrected before export" {
		t.Fatal(a, e)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = p.ReadPage(ctx, 0); e != context.Canceled {
		t.Fatal(e)
	}
	if _, _, e = f.Exact(ctx, p, 0, 4); e != context.Canceled {
		t.Fatal(e)
	}
}
func TestGeometry(t *testing.T) {
	src := reader(t, "raw", make([]byte, 8192))
	g := m.Geometry{PageSize: 512, PagesPerBlock: 8}
	for _, bad := range []m.Geometry{{}, {PageSize: 512}, {PageSize: math.MaxInt64, PagesPerBlock: 4}, {PageSize: 512, SpareSize: -1, PagesPerBlock: 4}, {PageSize: 512, SpareSize: 1, PagesPerBlock: 4}, {PageSize: 512, PagesPerBlock: 7}} {
		if _, e := m.NewPages("main", bad, src, nil, nil); e != f.ErrRange {
			t.Fatal(e)
		}
	}
	one := m.Mark{Area: m.Block, Index: 1, Condition: m.Bad, Source: "map"}
	for _, notes := range [][]m.Mark{
		{one, one}, {{}}, {{Area: m.Block, Index: 2, Condition: m.Bad, Source: "map"}},
		{{Area: m.Main, Index: 16, Condition: m.Corrected, Source: "map"}},
		{{Area: m.Spare, Index: 2, Condition: m.Verified, Source: "map"}},
		{{Area: m.Main, Index: 2, Condition: m.Bad, Source: "map"}},
		{{Area: "invalid", Condition: m.Bad, Source: "map"}}, make([]m.Mark, 65537),
	} {
		if _, e := m.NewPages("main", g, src, nil, notes); e == nil {
			t.Fatal("accepted mark")
		}
	}
	if _, e := m.NewPages("main", g, src, src, nil); e == nil {
		t.Fatal("unexpected second input")
	}
	p, e := m.NewPages("main", g, src, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := p.SpareView(); e != f.ErrRange {
		t.Fatal(e)
	}
	for _, i := range []int64{-1, 16, math.MaxInt64} {
		if _, e := p.Locate(i); e != f.ErrRange {
			t.Fatal(e)
		}
	}
	g.SpareSize = 16
	if _, e := m.NewPages("main", g, src, reader(t, "t", make([]byte, 255)), nil); e == nil {
		t.Fatal("short tags")
	}
}
func FuzzPages(fz *testing.F) {
	fz.Add([]byte("1234567"), byte(6), byte(3), uint16(10), uint16(17))
	fz.Fuzz(func(t *testing.T, data []byte, unit, extra byte, pos, count uint16) {
		if len(data) == 0 || len(data) > 512 {
			return
		}
		n, k := int(unit)%64+1, int(extra)%13+1
		src := bytes.Repeat(data, (8*(n+k)+len(data)-1)/len(data))[:8*(n+k)]
		var main, tags []byte
		for i := 0; i < len(src); i += n + k {
			main = append(main, src[i:i+n]...)
			tags = append(tags, src[i+n:i+n+k]...)
		}
		g := m.Geometry{PageSize: int64(n), SpareSize: int64(k), PagesPerBlock: 4}
		a, e := m.NewPages("a", g, reader(t, "r", src), nil, nil)
		if e != nil {
			t.Fatal(e)
		}
		b, e := m.NewPages("b", g, reader(t, "d", main), reader(t, "s", tags), nil)
		if e != nil {
			t.Fatal(e)
		}
		for _, p := range []*m.Pages{a, b} {
			side, e := p.SpareView()
			if e != nil {
				t.Fatal(e)
			}
			for i, v := range []f.View{p, side} {
				want := [][]byte{main, tags}[i]
				start := int(pos) % len(want)
				size := 1 + int(count)%(len(want)-start)
				got, ok, e := f.Exact(t.Context(), v, int64(start), int64(size))
				if e != nil || !ok || !bytes.Equal(want[start:start+size], got) {
					t.Fatal(start, size, e)
				}
			}
		}
	})
}
