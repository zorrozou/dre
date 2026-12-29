package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func physicalFixture() (inode, []inode) {
	b := make([]byte, 32)
	be.PutUint64(b[8:], 64<<21|2)
	be.PutUint64(b[16:], 2<<9)
	be.PutUint64(b[24:], 82<<21|1)
	old := inode{number: 192, mode: regular, links: 1, format: extents, gen: 11, size: 9181, lsn: 101, count: 2, birth: 91, body: b}
	noLink := old
	noLink.body = nil
	noLink.links = 0
	noLink.lsn = 112
	trim := noLink
	trim.lsn = 119
	trim.count = 1
	trim.size = 0
	trim.body = b[:16]
	retired := inode{number: 192, gen: 12, birth: 91, lsn: 130}
	diskCopy := old
	diskCopy.body = make([]byte, 192)
	copy(diskCopy.body, b)
	return diskCopy, []inode{retired, trim, noLink, old}
}

func TestPhysicalIdentity(t *testing.T) {
	in, row := physicalFixture()
	for _, versions := range [][]inode{row, {row[0], row[3]}, {row[0], row[2], row[3]}} {
		if !physicalHistory(in, versions, 140) {
			t.Fatal(versions)
		}
	}
	if physicalHistory(in, row, 130) || physicalHistory(in, nil, 140) {
		t.Fatal("no corroboration")
	}
	for i, change := range []func(*inode, []inode){
		func(p *inode, _ []inode) { p.lsn++ },
		func(p *inode, _ []inode) { p.birth++ },
		func(p *inode, _ []inode) { p.gen++ },
		func(p *inode, _ []inode) { p.size-- },
		func(p *inode, _ []inode) { p.format = btree },
		func(p *inode, _ []inode) { p.mode = directory },
		func(p *inode, _ []inode) { p.count = 1 << 28 },
		func(p *inode, _ []inode) { p.body[5] ^= 2 },
		func(p *inode, _ []inode) { p.links = 0 },
		func(_ *inode, h []inode) { h[0].gen++ },
		func(_ *inode, h []inode) { h[0].number++ },
		func(_ *inode, h []inode) { h[1].body = bytes.Repeat([]byte{1}, 16) },
		func(_ *inode, h []inode) { h[1].links = 1 },
		func(_ *inode, h []inode) { h[2].body = bytes.Repeat([]byte{1}, 32) },
		func(_ *inode, h []inode) { h[2].size = 0 },
		func(_ *inode, h []inode) { h[2].lsn = h[1].lsn },
		func(_ *inode, h []inode) { h[3].body = nil },
	} {
		p, h := physicalFixture()
		change(&p, h)
		if physicalHistory(p, h, 140) {
			t.Fatal(i)
		}
	}
}

func TestPhysicalFreeHome(t *testing.T) {
	ctx := t.Context()
	makeDisk := func() *disk {
		return &disk{geometry: geometry{block: 4096, sector: 512, inodeSize: 512, inopb: 8, blocks: 128, agblocks: 128, ags: 1, agbits: 7, inobits: 3, sparse: true},
			groups:        []ag{{filesOK: true, spaceOK: true, extents: []region{{24, 32}, {64, 66}, {82, 83}}, inodes: []chunk{{first: 128}}}},
			cleanEndpoint: true, logHead: 140}
	}
	for _, n := range []uint64{192, 198, 255} {
		if pos, ok := makeDisk().detachedHome(n); !ok || pos != 24 {
			t.Fatal(n, pos, ok)
		}
	}
	for i, change := range []func(*ag){
		func(g *ag) { g.extents[0].end = 31 },
		func(g *ag) { g.extents[0].first = 25 },
		func(g *ag) { g.inodes = append(g.inodes, chunk{first: 192, holes: 0xffff}) },
		func(g *ag) { g.system = []region{{27, 28}} },
		func(g *ag) { g.owners = &ownerTable{occupied: []region{{28, 29}}} },
		func(g *ag) { g.spaceOK = false },
		func(g *ag) { g.filesOK = false },
		func(g *ag) { g.refUnknown = true },
		func(g *ag) { g.mapUnknown = true },
		func(g *ag) { g.mismatches = []shareMismatch{{region: region{29, 30}}} },
	} {
		d := makeDisk()
		change(&d.groups[0])
		if _, ok := d.detachedHome(192); ok {
			t.Fatal(i)
		}
	}
	in, h := physicalFixture()
	s := scanner{d: makeDisk(), hist: map[uint64][]inode{192: h, 193: h, 194: nil}}
	if e := s.preparePhysical(ctx); e != nil || len(s.oldHomes) != 1 || len(s.physical) != 2 || s.physical[0] != 192 {
		t.Fatal(s.oldHomes, s.physical, e)
	}
	raw := make([]byte, 512)
	be.PutUint64(raw[64:], 3)
	if !s.physicalFork(ctx, in, raw) {
		t.Fatal("healthy mapping")
	}
	for i, change := range []func(*inode, []byte){
		func(p *inode, _ []byte) { be.PutUint64(p.body[8:], 30<<21|2) },
		func(p *inode, _ []byte) { be.PutUint64(p.body[24:], 65<<21|1) },
		func(p *inode, _ []byte) { p.body[0] = 128 },
		func(p *inode, _ []byte) { be.PutUint64(p.body[16:], 3<<9) },
		func(p *inode, _ []byte) { p.size = 4096 },
		func(_ *inode, b []byte) { b[71] = 4 },
	} {
		x, _ := physicalFixture()
		b := bytes.Clone(raw)
		change(&x, b)
		if s.physicalFork(ctx, x, b) {
			t.Fatal("invalid mapping", i)
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if e := s.preparePhysical(stopped); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, _, e := s.physicalObject(stopped, 192); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := s.Next(ctx, 3, 4); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
}

func FuzzPhysicalIdentity(t *testing.F) {
	in, _ := physicalFixture()
	t.Add(in.body, int64(9181), uint64(2), uint64(1))
	t.Fuzz(func(t *testing.T, b []byte, size int64, count, other uint64) {
		if len(b) > 4096 {
			return
		}
		p, h := physicalFixture()
		p.body, p.size, p.count = b, size, count
		h[1].count = other
		if physicalHistory(p, h, 140) && (p.size != 9181 || p.count != 2 || len(b) < 32 || !bytes.Equal(b[:32], h[3].body) || other != 1) {
			t.Fatal("invalid physical identity")
		}
	})
}
