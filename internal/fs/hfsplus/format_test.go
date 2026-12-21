package hfsplus

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func headerVolume(t *testing.T, raw []byte) f.Volume {
	t.Helper()
	v, e := f.ReaderView("data", "1", bytes.NewReader(raw), int64(len(raw)), nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("case", "1", []f.Member{{ID: "data", Role: "data", Size: int64(len(raw)), Version: "1", View: v}})
	if e != nil {
		t.Fatal(e)
	}
	return vol
}
func TestAlternateHeader(t *testing.T) {
	raw := make([]byte, 1<<16)
	h := raw[1024:1536]
	be.PutUint32(h, 0x482b0004)
	be.PutUint32(h[4:], 0x100)
	be.PutUint32(h[40:], 4096)
	be.PutUint32(h[44:], 16)
	alt := raw[len(raw)-1024:]
	copy(alt, h)
	be.PutUint32(alt[68:], 32)
	v := headerVolume(t, raw)
	d, p, e := probe(t.Context(), v)
	if d == nil || p.Unsupported != "" || e != nil {
		t.Fatal(p, e)
	}
	for _, pos := range []int{0, 3, 41, 47, 104} {
		alt[pos] ^= 1
		if _, p, e := probe(t.Context(), v); e != nil || p.Unsupported == "" {
			t.Fatal(pos, p, e)
		}
		alt[pos] ^= 1
	}
	for _, flags := range []uint32{0, 0x900, 0x2100} {
		be.PutUint32(h[4:], flags)
		if _, p, e := probe(t.Context(), v); e != nil || p.Unsupported == "" {
			t.Fatal(flags, p, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = (Driver{}).Probe(ctx, v); e != context.Canceled {
		t.Fatal(e)
	}
}

func TestOwnership(t *testing.T) {
	d := disk{block: 1, total: 340, claims: []claim{
		{1, 200, forkID{1, false}}, {200, 300, forkID{2, false}}, {14, 16, forkID{3, false}},
		{30, 40, forkID{3, true}}, {60, 300, forkID{4, true}}, {310, 340, forkID{5, false}},
	}}
	bad, e := d.conflicts(t.Context())
	if e != nil || len(bad) != 5 || bad[forkID{5, false}] {
		t.Fatal(bad, e)
	}
	d = disk{block: 4096, total: 100}
	for i := range 4 {
		raw := make([]byte, 64)
		be.PutUint32(raw, 3)
		be.PutUint32(raw[4:], 10)
		switch i {
		case 0:
			be.PutUint32(raw[16:], 6)
			be.PutUint32(raw[20:], 1)
		case 1:
			be.PutUint32(raw, 0)
		case 2:
			be.PutUint32(raw[4:], math.MaxUint32)
		case 3:
			be.PutUint32(raw, 97)
		}
		if _, _, e := d.record(extentRecord{raw: raw}); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(i, e)
		}
	}
}

func TestPathThread(t *testing.T) {
	root := entry{id: 2, catalogName: catalogName{parent: 1, folder: true, raw: "root"}}
	dir := entry{id: 16, catalogName: catalogName{parent: 2, folder: true, raw: "\x00d"}}
	file := entry{id: 17, catalogName: catalogName{parent: 16, raw: "\x00a"}}
	c := catalog{nodes: map[uint32]entry{2: root, 16: dir}, back: map[uint32]catalogName{2: root.catalogName, 16: dir.catalogName, 17: file.catalogName}}
	if s, ok, priv := c.path(file); s.String() != "d/a" || !ok || priv {
		t.Fatal(s, ok, priv)
	}
	delete(c.back, 16)
	if _, ok, _ := c.path(file); ok {
		t.Fatal("unproven ancestor")
	}
	dir.parent = 16
	c.nodes[16] = dir
	c.back[16] = dir.catalogName
	if _, ok, _ := c.path(file); ok {
		t.Fatal("cycle")
	}
}

func FuzzSlots(fz *testing.F) {
	b := make([]byte, 512)
	be.PutUint16(b[10:], 2)
	be.PutUint16(b[510:], 14)
	be.PutUint16(b[508:], 20)
	be.PutUint16(b[506:], 50)
	fz.Add(b)
	fz.Add([]byte{})
	fz.Fuzz(func(t *testing.T, raw []byte) {
		rows, e := slots(raw)
		if e != nil {
			return
		}
		next := 14
		for _, r := range rows {
			if len(r) == 0 || len(r) != cap(r) || len(r)%2 != 0 || !bytes.Equal(raw[next:next+len(r)], r) {
				t.Fatal(len(r))
			}
			next += len(r)
		}
		if next > len(raw)-2*(len(rows)+1) {
			t.Fatal(next)
		}
	})
}

func FuzzFork(fz *testing.F) {
	good := make([]byte, 80)
	be.PutUint64(good, 512)
	be.PutUint32(good[12:], 2)
	be.PutUint32(good[16:], 5)
	be.PutUint32(good[20:], 2)
	fz.Add(good)
	fz.Add(make([]byte, 80))
	fz.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 512 {
			return
		}
		d := disk{id: "v", m: f.Member{ID: "data"}, header: make([]byte, 512), block: 4096, total: 16384}
		x, e := d.assemble(t.Context(), forkID{42, false}, 9, raw)
		if e != nil {
			return
		}
		var pos int64
		for _, r := range x.runs {
			if !r.Span.Valid() || r.Offset != pos || r.State == f.Data && (r.Physical <= 0 || r.Physical+r.Length > d.total*d.block) {
				t.Fatal(r)
			}
			pos += r.Length
		}
		if pos != int64(u32(raw, 12))*4096 || x.size > pos {
			t.Fatal(pos, x)
		}
	})
}
