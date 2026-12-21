package xfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestRTSummaryOrderAndBounds(t *testing.T) {
	ctx := context.Background()
	g := geometry{block: 4096, rtGeometry: rtGeometry{rtMapBlocks: 1, rtCount: 32, rtUnit: 4, rtBlocks: 128, rtFree: 8}}
	for _, part := range []struct {
		order binary.ByteOrder
		name  string
	}{{le, "little endian"}, {be, "big endian"}} {
		bitmap := make([]byte, 4)
		summary := make([]byte, 24)
		part.order.PutUint32(bitmap, 0x0ff00000)
		part.order.PutUint32(summary[12:], 1)
		a, s, e := g.rtChoose(ctx, bitmap, summary)
		if e != nil || s != part.name || len(a) != 1 || a[0] != (region{80, 112}) {
			t.Fatal(a, s, e)
		}
		if _, _, e = g.rtChoose(ctx, bitmap, summary[:21]); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(e)
		}
		if _, _, e = g.rtChoose(ctx, bitmap[:3], summary); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
		part.order.PutUint32(summary[8:], 2)
		if _, _, e = g.rtChoose(ctx, bitmap, summary); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(e)
		}
		g.rtFree++
		part.order.PutUint32(summary[8:], 0)
		if _, _, e = g.rtChoose(ctx, bitmap, summary); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(e)
		}
		g.rtFree--
	}
	g.rtFree = 0
	a, s, e := g.rtChoose(ctx, make([]byte, 4), make([]byte, 24))
	if e != nil || s != "both orders identical" || len(a) != 0 {
		t.Fatal(a, s, e)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e = g.rtChoose(ctx, make([]byte, 4), make([]byte, 24)); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestRTCrossPage(t *testing.T) {
	// One run straddles the end of bitmap block 0. It belongs in column 0,
	// not both columns. A second run starts in the partial last block.
	g := geometry{block: 512, rtGeometry: rtGeometry{rtMapBlocks: 2, rtCount: 4111, rtUnit: 8, rtBlocks: 4111 * 8, rtFree: 19}}
	bm := make([]byte, 1024)
	bm[511], bm[512], bm[513] = 0xff, 0xff, 0xf0
	sum := make([]byte, 512)
	le.PutUint32(sum[(4*2)*4:], 1)
	le.PutUint32(sum[(1*2+1)*4:], 1)
	a, _, err := g.rtChoose(context.Background(), bm, sum)
	if err != nil || len(a) != 2 || a[0] != (region{4088 * 8, 4104 * 8}) || a[1] != (region{4108 * 8, 4111 * 8}) {
		t.Fatal(a, err)
	}
}

func TestRTFork(t *testing.T) {
	d := disk{geometry: geometry{block: 4096, rtGeometry: rtGeometry{rtMapBlocks: 1, rtCount: 5, rtUnit: 4, rtBlocks: 20}, logstart: 4, logblocks: 4}}
	record := func(off, start, n uint64, unwritten bool) []byte {
		b := make([]byte, 16)
		be.PutUint64(b, off<<9)
		be.PutUint64(b[8:], start<<21|n)
		if unwritten {
			b[0] |= 128
		}
		return b
	}
	fork := func(b ...[]byte) error {
		_, e := d.fork(context.Background(), inode{realtime: true, format: extents, count: uint64(len(b)), body: bytes.Join(b, nil)})
		return e
	}
	a := record(0, 0, 1, false)
	b := record(1, 1, 3, true)
	c := record(12, 4, 4, false)
	if e := fork(a, b, c); e != nil {
		t.Fatal(e)
	}
	if _, e := d.extent(a); e == nil {
		t.Fatal("RT block zero accepted on data volume")
	}
	if _, e := d.extent(c); e == nil {
		t.Fatal("internal log accepted on data volume")
	}
	for _, v := range [][][]byte{
		{a}, {b}, {a, record(1, 5, 3, true)}, {a, record(5, 1, 3, true)}, {a, b, record(8, 0, 4, false)},
		{record(9, 4, 4, false)}, {record(0, 16, 5, false)}, {record(0, 20, 4, false)}, {record(0, 4, 0, false)},
	} {
		if e := fork(v...); e == nil {
			t.Fatal(v)
		}
	}
	if _, ok := d.staleExtents(inode{body: c, format: extents, birth: 1, lsn: 2}); ok {
		t.Fatal("ambiguous member chosen")
	}
}

func TestRTSeparateClaims(t *testing.T) {
	d := disk{geometry: geometry{block: 4096, agbits: 4, ags: 1, agblocks: 16, blocks: 16, rtGeometry: rtGeometry{rtMapBlocks: 1, rtCount: 16, rtUnit: 1, rtBlocks: 16}}, rtSpace: ag{spaceOK: true, extents: []region{{1, 3}, {5, 16}}}}
	d.groups = []ag{{spaceOK: true, extents: []region{{3, 5}}}}
	member := func(id, role string) f.Member {
		view, e := f.ReaderView(id, "v1", bytes.NewReader(make([]byte, 65536)), 65536, nil)
		if e != nil {
			t.Fatal(e)
		}
		return f.Member{ID: id, Role: role, Version: "v1", Size: 65536, View: view}
	}
	d.m = member("data", "data")
	d.rt = member("fast", rtRole)
	mk := func(n, lsn, block, num uint64, rt bool) inode {
		v := make([]byte, 16)
		be.PutUint64(v[8:], block<<21|num)
		return inode{number: n, mode: regular, format: extents, count: 1, size: int64(num * 4096), lsn: lsn, gen: 1, birth: 3, body: v, realtime: rt}
	}
	old := mk(20, 9, 1, 6, true)
	data := mk(21, 10, 1, 1, false)
	other := mk(22, 11, 6, 1, true)
	s := scanner{d: &d, hist: map[uint64][]inode{21: {data}, 22: {other}}}
	ctx := context.Background()
	ix, e := s.claimsFor(ctx, d.rt, true)
	if e != nil {
		t.Fatal(e)
	}
	r, e := d.mapping(ctx, old, true)
	if e != nil || len(r) != 3 || r[0].Member != "fast" || r[0].Length != 8192 || r[1].State != f.Missing || r[1].Length != 8192 || r[2].Physical != 5*4096 {
		t.Fatal(r, e)
	}
	out, n, e := ix.RestrictDeleted(ctx, d.rt, logged(old), owner(old), r)
	if e != nil || n != 4096 || len(out) != 4 || out[0].Length != 8192 || out[2].Length != 4096 || out[3].State != f.Missing {
		t.Fatal(out, n, e)
	}
}

func FuzzRTBitmap(fz *testing.F) {
	fz.Add([]byte{0xff, 0, 0, 0}, append(make([]byte, 12), append([]byte{1}, make([]byte, 11)...)...), byte(31), byte(8))
	fz.Add([]byte{0, 0, 0, 0}, make([]byte, 24), byte(31), byte(0))
	fz.Fuzz(func(t *testing.T, bm, sum []byte, x, frees byte) {
		n := int64(x) + 1
		g := geometry{block: 4096, rtGeometry: rtGeometry{rtMapBlocks: 1, rtCount: n, rtUnit: 4, rtBlocks: n * 4, rtFree: int64(frees)}}
		a, s, e := g.rtChoose(context.Background(), bm, sum)
		if e != nil {
			return
		}
		var total, stop int64
		for i, v := range a {
			if v.first < 0 || i > 0 && v.first <= stop || v.first >= v.end || v.end > n*4 || v.first%4 != 0 || v.end%4 != 0 {
				t.Fatal(v)
			}
			total += v.end - v.first
			stop = v.end
		}
		if s == "" || total != g.rtFree*4 {
			t.Fatal(a, s)
		}
	})
}
