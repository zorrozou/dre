package xfs

import (
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestReferenceAllocation(t *testing.T) {
	const b = 1024
	const size = 128 * b
	ctx := t.Context()
	var page []byte
	create := func(t *testing.T) *disk {
		t.Helper()
		raw := make([]byte, size)
		page = raw[5*b : 6*b]
		copy(page, "R3FC")
		be.PutUint16(page[6:], 3)
		be.PutUint64(page[8:], math.MaxUint64)
		be.PutUint64(page[16:], 10)
		for j, x := range []uint32{32, 2, 3, 40, 4, 2, cowFlag | 24, 1, 1} {
			be.PutUint32(page[56+4*j:], x)
		}
		view, e := f.ReaderView("data", "test", bytes.NewReader(raw), size, nil)
		if e != nil {
			t.Fatal(e)
		}
		return &disk{geometry: geometry{id: "x", meta: make([]byte, 16), reflink: true, sector: 512, block: b, ags: 1, agbits: 7, blocks: 128, agblocks: 128},
			m:      f.Member{ID: "data", Size: size, View: view},
			groups: []ag{{refRoot: agIndexRoot{5, 1, 1}, spaceOK: true, filesOK: true, extents: []region{{41, 43}, {50, 64}}, system: []region{{0, 8}}}}}
	}
	seal := func() { le.PutUint32(page[52:], 0); le.PutUint32(page[52:], crc32.Checksum(page, table)) }
	d := create(t)
	seal()
	q := u.Query{Member: "data", Span: f.Span{Offset: 24*b + 1, Length: 18 * b}}
	var out []u.Observation
	e := d.reportRefs(ctx, 0, q, q.Span, func(v u.Observation) error { out = append(out, v); return nil })
	if e != nil || len(out) != 3 || out[0].Kind != u.Used || out[0].Length != b-1 || out[1].Kind != u.Shared || out[2].Kind != u.Shared || out[2].End() != q.End() {
		t.Fatal(e, out)
	}
	if e = d.reportRefs(ctx, 0, q, q.Span, func(u.Observation) error { return f.ErrBudget }); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	if e = d.protectRefs(ctx, 0); e != nil {
		t.Fatal(e)
	}
	g := &d.groups[0]
	if !g.refConflict || g.refUnknown {
		t.Fatal(g)
	}
	for i, want := range map[int64]bool{24: true, 25: false, 32: false, 40: false, 41: true, 42: true, 43: false, 44: false, 50: false} {
		if _, held := g.boundary(i, i+1); held != want {
			t.Fatal(i, held, want)
		}
	}
	for name, mutate := range map[string]func(*disk){
		"wrong root":      func(d *disk) { d.groups[0].refRoot.block = 4 },
		"zero levels":     func(d *disk) { d.groups[0].refRoot.levels = 0 },
		"too deep":        func(d *disk) { d.groups[0].refRoot.levels = 13 },
		"wrong pages":     func(d *disk) { d.groups[0].refRoot.pages++ },
		"log":             func(d *disk) { d.logstart = 33; d.logblocks = 1 },
		"header":          func(_ *disk) { be.PutUint32(page[56:], 1) },
		"inodes":          func(d *disk) { d.groups[0].system = append(d.groups[0].system, region{31, 33}) },
		"tree itself":     func(d *disk) { d.groups[0].system = nil; be.PutUint32(page[56:], 5) },
		"shared overlap":  func(_ *disk) { be.PutUint32(page[68:], 33) },
		"staging overlap": func(_ *disk) { be.PutUint32(page[80:], cowFlag|40) },
		"wrong order":     func(_ *disk) { be.PutUint32(page[68:], 28) },
		"zero":            func(_ *disk) { be.PutUint32(page[64:], 0) },
		"bad domain":      func(_ *disk) { be.PutUint32(page[80:], 24) },
		"tail":            func(_ *disk) { be.PutUint32(page[84:], math.MaxUint32) },
		"oversized":       func(_ *disk) { be.PutUint16(page[6:], math.MaxUint16) },
	} {
		t.Run(name, func(t *testing.T) {
			d := create(t)
			mutate(d)
			seal()
			if got, _, err := d.refcounts(ctx, 0); err == nil || len(got) != 0 {
				t.Fatal(err, got)
			}
			if err := d.protectRefs(ctx, 0); err != nil || !d.groups[0].refUnknown {
				t.Fatal(err)
			}
			if free, err := d.groups[0].unused(51); free || !errors.Is(err, f.ErrGap) {
				t.Fatal(free, err)
			}
			if free, err := d.groups[0].unused(36); free || err != nil {
				t.Fatal(free, err)
			}
		})
	}
	d = create(t)
	seal()
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e := d.refcounts(stopped, 0); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
