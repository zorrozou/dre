package xfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"testing"
)

func cutTestEndpoints() (inode, inode, inode) {
	old := inode{number: 192, gen: 8, birth: 33, lsn: 10, mode: regular, format: extents, links: 1, size: 3*4096 + 79, count: 1, body: make([]byte, 16), forkBlocks: 4, releaseMapped: true}
	be.PutUint64(old.body[8:], 64<<21|4)
	cur := old
	cur.body = bytes.Clone(old.body)
	be.PutUint64(cur.body[8:], 64<<21|2)
	cur.lsn, cur.size, cur.forkBlocks = 20, 4097, 2
	now := cur
	now.releaseMapped = false
	now.body = append(bytes.Clone(cur.body), 0xaa)
	return now, cur, old
}

func TestCutVersions(t *testing.T) {
	now, cur, old := cutTestEndpoints()
	if p, r, yes := cutVersions(now, []inode{cur, old}, 30); !yes || r != 0 || p.size != old.size {
		t.Fatal("matching endpoints")
	}
	for i, change := range []func(*inode){
		func(v *inode) { v.gen++ }, func(v *inode) { v.birth++ }, func(v *inode) { v.lsn++ },
		func(v *inode) { v.links = 0 }, func(v *inode) { v.links = 2 }, func(v *inode) { v.size++ },
		func(v *inode) { v.count = 0 }, func(v *inode) { v.number++ }, func(v *inode) { v.mode = directory },
		func(v *inode) { v.attributeCount++ }, func(v *inode) { v.forkBlocks++ }, func(v *inode) { v.format = btree }, func(v *inode) { v.realtime = true },
		func(v *inode) { v.body[15] ^= 1 }, func(v *inode) { v.body = v.body[:15] },
	} {
		p, c, _ := cutTestEndpoints()
		change(&p)
		if _, _, yes := cutVersions(p, []inode{cur, old}, 30); yes {
			t.Fatalf("physical change %d", i)
		}
		change(&c)
		if _, _, yes := cutVersions(now, []inode{c, old}, 30); yes {
			t.Fatalf("terminal change %d", i)
		}
	}
	for i, change := range []func(*inode){
		func(v *inode) { v.releaseMapped = false }, func(v *inode) { v.coreOnly = true },
		func(v *inode) { v.size = cur.size }, func(v *inode) { v.size = 1 }, func(v *inode) { v.lsn = cur.lsn },
		func(v *inode) { v.gen++ }, func(v *inode) { v.birth = 0 }, func(v *inode) { v.number++ },
		func(v *inode) { v.count = 22 }, func(v *inode) { v.links = 2 }, func(v *inode) { v.mode = 0 },
	} {
		p := old
		change(&p)
		if _, _, yes := cutVersions(now, []inode{cur, p}, 30); yes {
			t.Fatalf("prior change %d", i)
		}
	}
	for _, h := range [][]inode{nil, {cur}, {cur, old, old}, {old, cur}} {
		if _, _, yes := cutVersions(now, h, 30); yes {
			t.Fatal("unexplained chain")
		}
	}
	if _, _, yes := cutVersions(now, []inode{cur, old}, cur.lsn); yes {
		t.Fatal("not anchored")
	}
}

func TestCutPreimage(t *testing.T) {
	const b = 4096
	ctx := t.Context()
	v, e := f.ReaderView("data", "cut", bytes.NewReader(nil), 128*b, nil)
	if e != nil {
		t.Fatal(e)
	}
	build := func(events ...u.Observation) *u.Index {
		t.Helper()
		idx, e := u.New(v.Descriptor(), events)
		if e != nil {
			t.Fatal(e)
		}
		return idx
	}
	d := &disk{geometry: geometry{id: "test", agblocks: 128, blocks: 128, ags: 1, agbits: 7, inobits: 3, block: b, inodeSize: 512, inopb: 8},
		m: f.Member{ID: "data", Size: 128 * b, View: v}, groups: []ag{{filesOK: true, spaceOK: true, extents: []region{{66, 68}}}}, logHead: 30, cleanEndpoint: true, releases: newReleaseIndex()}
	a := newDataRelease(d)
	d.releases.data = a
	for _, lsn := range []uint64{10, 20} {
		a.images[spaceImage{0, lsn}] = true
	}
	now, cur, old := cutTestEndpoints()
	log := u.Observation{Span: f.Span{Offset: 64 * b, Length: 4 * b}, Source: "inode", Kind: u.Claimed, Owner: owner(old), Confirmed: true, At: logged(old)}
	live := log
	live.Span.Length = 2 * b
	live.At = logged(cur)
	freed := u.Observation{Span: f.Span{Offset: 66 * b, Length: 2 * b}, Source: "log", Kind: u.Released, At: u.Stamp{Timeline: "xlog/test", Order: 20}, Confirmed: true}
	a.idx = build(freed)
	s := scanner{d: d, usage: build(log, live)}
	h := []inode{cur, old}
	obj, ok, e := s.truncateObject(ctx, now, h)
	if e != nil || !ok || obj.Status != f.Historical || !obj.RequirePartial || obj.Size != old.size ||
		len(obj.Links) != 0 || len(obj.Runs) != 2 || obj.Runs[0].State != f.Missing || obj.Runs[0].Length != 2*b ||
		obj.Runs[1].Physical != 66*b || obj.Runs[1].Offset != 2*b || obj.Runs[1].Length != b+79 || obj.Runs[1].State != f.Data {
		t.Fatalf("released suffix: %+v %v", obj, e)
	}
	no := func(label string) {
		t.Helper()
		if _, ok, e := s.truncateObject(ctx, now, h); ok || !errors.Is(e, f.ErrGap) {
			t.Fatalf("%s %v %v", label, ok, e)
		}
	}
	a.idx = build()
	no("missing release")
	later := freed
	later.At.Order++
	later.Kind = u.Claimed
	a.idx = build(freed, later)
	no("later allocation")
	a.idx = build(freed)
	for _, name := range []string{"another", owner(old)} {
		last := log
		last.Owner = name
		last.At.Order = 24
		last.Span = f.Span{Offset: 68*b - 1, Length: 1}
		s.usage = build(log, live, last)
		no("reuse beyond logical EOF")
	}
	s.usage = build(live)
	no("no observed prior claim")
	s.usage = build(log, live)
	d.releases.cancelled[192+32] = 21
	no("slot withdrawn")
	delete(d.releases.cancelled, 192+32)
	d.releases.created[192] = 11
	no("slot created later")
	delete(d.releases.created, 192)
	for i, change := range []func(*inode){
		func(p *inode) { p.body[0] |= 128 }, func(p *inode) { p.body[6] = 2 },
		func(p *inode) { p.forkBlocks-- }, func(p *inode) { p.size += b },
		func(p *inode) { p.body[13] ^= 0x20 },
	} {
		_, _, prior := cutTestEndpoints()
		change(&prior)
		if _, ok, e := s.truncateObject(ctx, now, []inode{cur, prior}); ok || !isolated(e) {
			t.Fatalf("layout %d %v %v", i, ok, e)
		}
	}
	cancel, stop := context.WithCancel(ctx)
	stop()
	if _, _, e := s.truncateObject(cancel, now, h); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

// Linux journal cores and physical inodes use different byte orders.
// Do not confuse attribute allocations with ordinary data extents.
func TestCutCounts(t *testing.T) {
	meta := []byte("cut-test-volume!")
	d := disk{geometry: geometry{meta: meta}}
	for _, order := range []binary.ByteOrder{le, be} {
		for _, large := range []bool{false, true} {
			raw := make([]byte, 176)
			order.PutUint16(raw, 0x494e)
			raw[4] = 3
			order.PutUint64(raw[152:], 192)
			copy(raw[160:], meta)
			if large {
				order.PutUint64(raw[120:], 0x10)
				order.PutUint64(raw[24:], 7)
				order.PutUint32(raw[76:], 0x10102)
			} else {
				order.PutUint32(raw[76:], 7)
				order.PutUint16(raw[80:], 0x102)
			}
			in, e := d.decodeCore(raw, 192, order)
			if e != nil || in.count != 7 || large && in.attributeCount != 0x10102 || !large && in.attributeCount != 0x102 {
				t.Fatalf("core %s large %v: %d %d %v", order, large, in.count, in.attributeCount, e)
			}
		}
	}
}
