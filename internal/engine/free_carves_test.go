package engine

import (
	"context"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestCarveMask(t *testing.T) {
	span := func(at, n int64) c.Span { return c.Span{Offset: at, Length: n} }
	m := carveMask{view: c.ViewDescriptor{Read: span(73, 10000)}}
	seg := []c.AllocationSegment{
		{Span: span(0, 3000), Allocation: u.Free},
		{Span: span(3000, 500), Allocation: u.Shared},
		{Span: span(3500, 700), Allocation: u.Free, Unconfirmed: true},
		{Span: span(4200, 500), Allocation: u.Conflict},
		{Span: span(4700, 5300), Allocation: u.Free},
	}
	if e := m.allocation(span(0, 10000), seg); e != nil {
		t.Fatal(e)
	}
	if e := m.allocation(span(0, 10000), seg[1:]); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal(e)
	}
	objects := []c.Object{{Runs: []c.Run{
		{Span: span(0, 20), Member: "data", State: c.Data, Physical: 9729},
		{Span: span(20, 53), State: c.Decoded, Unit: &c.Unit{Inputs: []c.EncodedRange{{Member: "data", Physical: 1536, Length: 112}}}},
		{Span: span(73, 400), Member: "data", State: c.Data, Physical: 601},
		{Span: span(473, 130), Member: "data", State: c.Data, Physical: 801},
	}}}
	if e := m.mapped(t.Context(), objects, 1024, 512); e != nil {
		t.Fatal(e)
	}
	if e := m.mergeClaims(t.Context()); e != nil || len(m.claims) != 2 {
		t.Fatal(m, e)
	}
	for _, item := range []struct {
		w     c.Span
		state string
		stop  c.Span
	}{
		{span(0, 512), "free", c.Span{}},
		{span(511, 3), "claimed", span(512, 2)},
		{span(1511, 2200), "claimed", span(1511, 1049)},
		{span(2560, 440), "free", c.Span{}},
		{span(2998, 1400), "shared", span(3000, 500)},
		{span(3499, 2), "shared", span(3499, 1)},
		{span(3500, 1), "unknown", span(3500, 1)},
		{span(4200, 1500), "conflict", span(4200, 500)},
		{span(4700, 5028), "free", c.Span{}},
		{span(9728, 272), "claimed", span(9728, 272)},
	} {
		item.w.Offset += 73
		if item.stop.Valid() {
			item.stop.Offset += 73
		}
		got := m.assess(item.w)
		if got.State != item.state || got.Blocker != item.stop {
			t.Fatal(item, got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := m.mapped(ctx, objects, 1024, 512); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, at := range []int64{-1, 10000, 1 << 62} {
		objects[0].Runs[0].Physical = at
		if e := m.mapped(t.Context(), objects, 1024, 512); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(e)
		}
	}
}
