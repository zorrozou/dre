package fsdrivertest_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	ft "github.com/zorrozou/dre/pkg/fsdrivertest"
)

type fixtureLocator struct {
	mode                     string
	anchor                   []byte
	locates, probes, anchors int
}

func (d *fixtureLocator) Spec() f.Spec {
	version := "1"
	if d.mode == "version" && d.probes > 0 {
		version = "2"
	}
	return f.Spec{Name: "fixtureloc", Version: version}
}
func (d *fixtureLocator) Anchor() ([]byte, int64) {
	d.anchors++
	if d.anchor == nil {
		d.anchor = []byte("DREF")
	}
	switch d.mode {
	case "short":
		return []byte{1}, 0
	case "long":
		return make([]byte, 257), 0
	case "start":
		return d.anchor, -1
	case "far":
		return d.anchor, (16 << 20) + 1
	case "flip":
		if d.anchors > 1 {
			d.anchor[0] = 'X'
		}
	}
	return d.anchor, 2
}
func (d *fixtureLocator) Locate(ctx context.Context, v f.Volume) (int64, error) {
	if ctx.Err() != nil && d.mode != "ignore-locate" {
		return 0, ctx.Err()
	}
	if d.mode == "ignore-locate" {
		return 24, nil
	}
	d.locates++
	m, e := v.Single()
	if e != nil || m.Size != 59 {
		panic("incorrect suffix view")
	}
	b, ok, e := f.Exact(ctx, m.View, 7, 1)
	if e != nil || !ok {
		return 0, e
	}
	switch d.mode {
	case "before-anchor":
		return 5, nil
	case "overrun":
		return 60, nil
	case "wrapped":
		return math.MaxInt64, nil
	case "negative":
		return -1, nil
	case "io":
		return 0, f.ErrGap
	case "alternating":
		if d.locates == 2 {
			return 0, nil
		}
	case "read-past":
		_ = m.View.Read(ctx, f.Span{Offset: 59, Length: 1}, func(f.Piece) error { return nil })
	}
	return int64(b[0]), nil
}
func (d *fixtureLocator) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	if ctx.Err() != nil && d.mode != "ignore-probe" {
		return f.Probe{}, ctx.Err()
	}
	d.probes++
	m, e := v.Single()
	if e != nil || m.Size != 24 {
		panic("incorrect exact view")
	}
	p := f.Probe{Matched: true, VolumeID: "vol", BlockSize: 8}
	switch d.mode {
	case "ignore-probe":
		return p, nil
	case "no-block":
		p.BlockSize = 0
	case "negative-block":
		p.BlockSize = -1
	case "no-id":
		p.VolumeID = ""
	case "garbled":
		p.Reason = string([]byte{255})
	case "unsupported":
		p.Unsupported = "unsupported"
	case "false":
		p.Matched = false
	case "probe-flip":
		if d.probes == 2 {
			p.VolumeID = "second"
		}
	case "escape":
		_ = m.View.Read(ctx, f.Span{Offset: 24, Length: 1}, func(f.Piece) error { return nil })
	case "io-probe":
		return f.Probe{}, f.ErrGap
	}
	b, ok, e := f.Exact(ctx, m.View, 23, 1)
	if e != nil || !ok || b[0] != '!' {
		return f.Probe{}, e
	}
	return p, nil
}
func (*fixtureLocator) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("unexpected inventory")
}

func wrapped(t *testing.T, gaps ...f.Span) f.View {
	t.Helper()
	buf := make([]byte, 70)
	copy(buf[13:], "DREF")
	buf[18] = 24
	buf[34] = '!'
	v, e := f.ReaderView("wrapped", "1", bytes.NewReader(buf), 70, gaps)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestCheckLocator(t *testing.T) {
	want := f.Span{Offset: 11, Length: 24}
	d := &fixtureLocator{}
	r, e := ft.CheckLocator(t.Context(), d, wrapped(t), want, 8)
	if e != nil || r.Span != want || r.Probe.VolumeID != "vol" || r.ReadBytes != 8 || !r.AnchorHit || d.locates != 2 || d.probes != 2 {
		t.Fatal(r, e, d)
	}
	for _, test := range []struct {
		mode string
		off  int64
		gap  []f.Span
		hit  bool
	}{
		{"", 10, nil, false}, {"", 69, nil, false}, {"", 11, []f.Span{{Offset: 15, Length: 1}}, false},
		{"", 11, []f.Span{{Offset: 18, Length: 1}}, true}, {"", 11, []f.Span{{Offset: 34, Length: 1}}, true},
		{"unsupported", 11, nil, true}, {"false", 11, nil, true},
	} {
		d := &fixtureLocator{mode: test.mode}
		got, e := ft.CheckLocator(t.Context(), d, wrapped(t, test.gap...), f.Span{Offset: test.off}, 0)
		if e != nil || got.AnchorHit != test.hit || got.Span.Valid() || !test.hit && d.locates != 0 {
			t.Fatal(test, got, e)
		}
	}
}

func TestCheckLocatorRefusals(t *testing.T) {
	view := wrapped(t)
	want := f.Span{Offset: 11, Length: 24}
	for _, test := range []struct {
		mode string
		want error
	}{
		{"short", f.ErrRange}, {"long", f.ErrRange}, {"start", f.ErrRange}, {"far", f.ErrRange},
		{"overrun", f.ErrRange}, {"negative", f.ErrRange}, {"wrapped", f.ErrRange}, {"before-anchor", f.ErrRange},
		{"read-past", f.ErrRange}, {"escape", f.ErrRange}, {"flip", f.ErrCorrupt}, {"probe-flip", f.ErrCorrupt},
		{"version", f.ErrCorrupt}, {"alternating", f.ErrCorrupt}, {"ignore-locate", f.ErrCorrupt}, {"ignore-probe", f.ErrCorrupt},
		{"no-id", f.ErrCorrupt}, {"no-block", f.ErrCorrupt}, {"negative-block", f.ErrCorrupt}, {"garbled", f.ErrCorrupt},
		{"io", f.ErrGap}, {"io-probe", f.ErrGap}, {"unsupported", f.ErrCorrupt}, {"false", f.ErrCorrupt},
	} {
		t.Run(test.mode, func(t *testing.T) {
			_, e := ft.CheckLocator(t.Context(), &fixtureLocator{mode: test.mode}, view, want, 0)
			if !errors.Is(e, test.want) {
				t.Fatal(test.mode, e, test.want)
			}
		})
	}
	for _, input := range []f.Span{{Offset: -1}, {Offset: 70}, {Offset: 11, Length: 60}, {Length: -1}, {Offset: 11, Length: math.MaxInt64}} {
		if _, e := ft.CheckLocator(t.Context(), &fixtureLocator{}, view, input, 0); !errors.Is(e, f.ErrRange) {
			t.Fatal(input, e)
		}
	}
	for _, input := range []f.Span{{Offset: 11}, {Offset: 11, Length: 23}, {Offset: 10, Length: 24}} {
		if _, e := ft.CheckLocator(t.Context(), &fixtureLocator{}, view, input, 0); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(input, e)
		}
	}
	for _, budget := range []int64{3, 4, 7} {
		if _, e := ft.CheckLocator(t.Context(), &fixtureLocator{}, view, want, budget); !errors.Is(e, f.ErrBudget) {
			t.Fatal(budget, e)
		}
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, e := ft.CheckLocator(stopped, &fixtureLocator{}, view, want, 0); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
