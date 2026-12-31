package carve

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type scanMap []byte

func (scanMap) Spec() f.Spec { return f.Spec{Name: "test", Version: "1"} }
func (scanMap) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "unit", BlockSize: 1}, nil
}
func (scanMap) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("unexpected file scan")
}
func (scanMap) OrderedCarveAllocation() bool { return true }
func (scanMap) CarveClaims(context.Context, f.Scanner, func(f.Span) error) error {
	panic("separate history pass")
}
func (scanMap) AcceptAllocation(s f.Slot) bool { return s.ID == "data" && !s.Missing }
func (d scanMap) Allocation(_ context.Context, _ f.Volume, _ f.Probe, _ u.Query, emit func(u.Observation) error) error {
	for i, b := range d {
		k := []u.Kind{u.Free, u.Used, u.Unknown, u.Free}[b&3]
		if e := emit(u.Observation{Span: f.Span{Offset: int64(i), Length: 1}, Kind: k, Source: "test", Confirmed: b&3 < 2}); e != nil {
			return e
		}
	}
	return nil
}
func (d scanMap) index(t *testing.T) *u.FreeRanges {
	t.Helper()
	n := int64(len(d))
	view, e := f.ReaderView("raw", "b", bytes.NewReader(nil), n, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("v", "a", []f.Member{{ID: "data", Role: "data", Size: n, Version: "b", View: view}})
	if e != nil {
		t.Fatal(e)
	}
	p, _ := d.Probe(t.Context(), v)
	x, e := u.CollectFreeRanges(t.Context(), d, v, p, u.Query{Member: "data", Span: f.Span{Length: n}}, len(d))
	if e != nil {
		t.Fatal(e)
	}
	return x
}

type checkedReader struct {
	t       *testing.T
	start   int64
	mapping scanMap
	bytes.Reader
}

func (r *checkedReader) ReadAt(p []byte, off int64) (int, error) {
	lo, hi := off-r.start, off-r.start+int64(len(p))
	if lo < 0 || hi > int64(len(r.mapping)) {
		r.t.Fatal("out of view", lo, hi)
	}
	for _, b := range r.mapping[lo:hi] {
		if b&7 != 0 {
			r.t.Fatal("read skipped or missing byte", lo, hi, b)
		}
	}
	return r.Reader.ReadAt(p, off)
}

var scanRequest = c.Request{ScanConfirmedFree: true, FreeCarvesOnly: true}
var scanLiteral = driver.Driver{Name: "abc", Header: "ABC", Alternatives: []string{"CDE"}, Footer: "XY"}

func checkFreeScan(t *testing.T, raw, flags []byte, chunk, batch int64) {
	t.Helper()
	const base = 513
	d := make(scanMap, len(raw))
	var gaps, expected []c.Span
	var headers, footers, probes []int64
	for i := range d {
		d[i] = flags[i%len(flags)] & 7
		if d[i]&4 != 0 {
			w := c.Span{Offset: base + int64(i), Length: 1}
			gaps = AddGap(gaps, w)
			if d[i]&3 == 0 {
				expected = AddGap(expected, w)
			}
		}
	}
	for i := range raw {
		at := base + int64(i)
		match := func(s string) bool {
			if !bytes.HasPrefix(raw[i:], []byte(s)) {
				return false
			}
			for _, b := range d[i : i+len(s)] {
				if b != 0 {
					return false
				}
			}
			return true
		}
		if match("ABC") || match("CDE") {
			headers = append(headers, at)
		}
		if match("XY") {
			footers = append(footers, at)
		}
		if match("ABCZ") {
			probes = append(probes, at)
		}
	}
	r := &checkedReader{t, base, d, *bytes.NewReader(append(make([]byte, base), raw...))}
	span := c.Span{Offset: base, Length: int64(len(raw))}
	v, e := content.NewSource(r, "source", c.ViewDescriptor{ID: "view", Version: "v", Read: span}, gaps, chunk, 0)
	if e != nil {
		t.Fatal(e)
	}
	var got Markers
	x := d.index(t)
	probe := driver.Driver{Name: "probe", Header: "A", ProbeSize: 4, Accept: func(b []byte) bool { return string(b) == "ABCZ" }}
	for p := span.Offset; p < span.End(); p += batch {
		w := c.Span{Offset: p, Length: min(batch, span.End()-p)}
		if e = got.ExtendFree(t.Context(), v, w, 3*len(d), scanRequest, x, scanLiteral, probe); e != nil {
			t.Fatal(e)
		}
	}
	if len(got.Groups) != 2 || !slices.Equal(got.Groups[0].Headers, headers) || !slices.Equal(got.Groups[0].Footers, footers) ||
		!slices.Equal(got.Groups[1].Headers, probes) || !slices.Equal(got.Gaps, expected) {
		t.Fatalf("got %+v want %v %v %v gaps %v", got, headers, footers, probes, expected)
	}
}
func TestFreeScanBoundaries(t *testing.T) {
	raw := []byte("ABCDEXYABCZABCZXYAB-CDEABCZXY")
	for _, flags := range [][]byte{{0}, {1}, {2}, {3}, {4}, {5, 6, 7}, {0, 0, 0, 1, 0, 0, 0, 0, 3, 0, 4, 0, 0, 0, 0, 0, 0, 0, 0, 2}} {
		for chunk := int64(1); chunk <= 7; chunk++ {
			for batch := int64(1); batch <= int64(len(raw)); batch++ {
				checkFreeScan(t, raw, flags, chunk, batch)
			}
		}
	}
}

func FuzzFreeScanBoundaries(f *testing.F) {
	f.Add([]byte("ABCDEXYABCZAB-CX-Y"), []byte{0, 0, 0, 0, 4, 1, 0}, byte(3), byte(2))
	f.Add([]byte("XYCDEABCZCDEXY"), []byte{0}, byte(1), byte(4))
	f.Fuzz(func(t *testing.T, raw, flags []byte, chunk, batch byte) {
		if len(raw) == 0 || len(raw) > 128 || len(flags) == 0 {
			return
		}
		checkFreeScan(t, raw, flags, int64(chunk%17)+1, int64(batch%19)+1)
	})
}

type brokenScan struct {
	content.View
	mode int
}

func (v brokenScan) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if v.mode == 0 {
		return nil
	}
	return v.View.Read(ctx, w, func(b content.Piece) error {
		if v.mode == 1 {
			b.Offset++
		} else {
			b.Bytes = b.Bytes[:1]
		}
		_ = emit(b)
		return nil
	})
}
func TestFreeScanErrors(t *testing.T) {
	ctx := t.Context()
	raw := []byte("ABCDEABCZXY")
	span := c.Span{Length: int64(len(raw))}
	view := func(limit int64) *content.Source {
		v, e := content.NewSource(bytes.NewReader(raw), "d", c.ViewDescriptor{ID: "a", Read: span}, nil, 16, limit)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	v := view(0)
	x := make(scanMap, len(raw)).index(t)
	var got Markers
	fail := func(e error) {
		t.Helper()
		if e == nil || len(got.Groups) != 0 || len(got.Gaps) != 0 {
			t.Fatal(e, got)
		}
	}
	fail(got.Extend(ctx, v, span, 10, scanRequest, scanLiteral))
	fail(got.ExtendFree(ctx, v, span, 10, c.Request{}, x, scanLiteral))
	fail(got.ExtendFree(ctx, v, span, 10, scanRequest, nil, scanLiteral))
	fail(got.ExtendFree(ctx, v, span, 10, scanRequest, scanMap{0}.index(t), scanLiteral))
	fail(got.ExtendFree(ctx, v, span, 10, scanRequest, x))
	for _, bad := range []driver.Driver{{Header: "A", Offset: 1}, {Header: "A", ProbeMin: 1}, {Header: "A", UntilNext: true}, {Header: "A", PreviousHeaders: true}, {}} {
		fail(got.ExtendFree(ctx, v, span, 10, scanRequest, x, bad))
	}
	if v.ReadBytes() != 0 {
		t.Fatal("invalid request read", v.ReadBytes())
	}
	for i := range 3 {
		e := got.ExtendFree(ctx, brokenScan{v, i}, span, 10, scanRequest, x, scanLiteral)
		if !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(i, e)
		}
		fail(e)
	}
	fail(got.ExtendFree(ctx, view(4), span, 10, scanRequest, x, scanLiteral))
	fail(got.ExtendFree(ctx, v, span, 1, scanRequest, x, scanLiteral))
	stop, cancel := context.WithCancel(ctx)
	cancel()
	fail(got.ExtendFree(stop, v, span, 10, scanRequest, x, scanLiteral))
	if e := got.ExtendFree(ctx, v, span, 4, scanRequest, x, scanLiteral); e != nil || got.Count() != 4 {
		t.Fatal(e, got)
	}
}
