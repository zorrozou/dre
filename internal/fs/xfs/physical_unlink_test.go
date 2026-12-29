package xfs

import (
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestCoreOnlyEnvelope(t *testing.T) {
	v := inode{number: 145, birth: 40, gen: 5, mode: regular, format: extents, lsn: 100, size: 4101, count: 1, forkBlocks: 2}
	h := make([]byte, 56)
	off := int64(145 * 512)
	le.PutUint32(h[4:], 1)
	le.PutUint64(h[40:], 128)
	le.PutUint32(h[48:], 32)
	le.PutUint32(h[52:], 17*512)
	if a, b := releasedItem(h, 2, off, v); a || !b {
		t.Fatal(a, b)
	}
	for _, i := range []int{4, 8, 10, 40, 48, 52} {
		h[i] ^= 1
		if a, b := releasedItem(h, 2, off, v); a || b {
			t.Fatal(i, a, b)
		}
		h[i] ^= 1
	}
	for i, edit := range []func(*inode){
		func(v *inode) { v.links = 1 }, func(v *inode) { v.size = 0 },
		func(v *inode) { v.realtime = true }, func(v *inode) { v.format = btree },
		func(v *inode) { v.forkBlocks = 0 }, func(v *inode) { v.count = 22; v.forkBlocks = 22 },
		func(v *inode) { v.birth = 0 }, func(v *inode) { v.body = []byte{1} },
	} {
		w := v
		edit(&w)
		if a, b := releasedItem(h, 2, off, w); a || b {
			t.Fatal(i)
		}
	}
	v.mode, v.links = directory, 2
	if a, b := releasedItem(h, 2, off, v); a || !b {
		t.Fatal(a, b)
	}
}

func TestDirectoryMapContinuity(t *testing.T) {
	late := inode{mode: directory, format: extents, coreOnly: true, gen: 4, birth: 22, number: 130, lsn: 6, size: 8192, count: 3, forkBlocks: 3, links: 2}
	mid := late
	mid.lsn = 5
	early := mid
	early.coreOnly = false
	early.releaseMapped = true
	early.lsn = 4
	a := &dataRelease{}
	for _, v := range []inode{late, mid, early} {
		if err := a.checkDirectory(v); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.dirs) != 0 {
		t.Fatal("pending directory")
	}
	for i, edit := range []func(*inode){
		func(v *inode) { v.mode = regular }, func(v *inode) { v.format = local },
		func(v *inode) { v.gen++ }, func(v *inode) { v.birth++ }, func(v *inode) { v.size++ },
		func(v *inode) { v.lsn = 6 }, func(v *inode) { v.forkBlocks++ }, func(v *inode) { v.count-- },
		func(v *inode) { v.releaseMapped = false }, func(v *inode) { v.links++ },
	} {
		a = &dataRelease{}
		if err := a.checkDirectory(late); err != nil {
			t.Fatal(err)
		}
		v := early
		edit(&v)
		if err := a.checkDirectory(v); !errors.Is(err, f.ErrGap) {
			t.Fatal(i, err)
		}
	}
	a = &dataRelease{}
	if e := a.checkDirectory(late); e != nil {
		t.Fatal(e)
	}
	if e := a.finish(t.Context(), &disk{}, nil); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
}

func TestPhysicalMetadataRanges(t *testing.T) {
	ctx := t.Context()
	d := &disk{geometry: geometry{block: 4096, blocks: 128, agblocks: 128, ags: 1, inopb: 8, inodeSize: 512, agbits: 7, inobits: 3}, groups: []ag{{filesOK: true}}, physMeta: &physicalReservations{}}
	s := scanner{d: d}
	in, _ := physicalFixture()
	raw := make([]byte, 512)
	be.PutUint64(raw[64:], 3)
	item := make([]byte, 20)
	le.PutUint16(item[6:], 1)
	observe := func(n uint64) error {
		le.PutUint64(item[8:], n)
		return d.rememberTargets(ctx, logRecord{buffers: [][][]byte{{item}}})
	}
	for _, edge := range []uint64{83 * 8, 64*8 - 1, 66 * 8, 82*8 - 1} {
		if e := observe(edge); e != nil {
			t.Fatal(e)
		}
	}
	d.physMeta.ranges = normalizeRegions(d.physMeta.ranges)
	if !s.physicalFork(ctx, in, raw) {
		t.Fatal("touching edges")
	}
	saved := append([]region(nil), d.physMeta.ranges...)
	for _, bad := range []uint64{64 * 8, 66*8 - 1, 82 * 8, 83*8 - 1} {
		d.physMeta.ranges = append([]region(nil), saved...)
		if e := observe(bad); e != nil {
			t.Fatal(e)
		}
		d.physMeta.ranges = normalizeRegions(d.physMeta.ranges)
		if s.physicalFork(ctx, in, raw) {
			t.Fatal("metadata overlap", bad)
		}
	}
	d.physMeta.ranges = nil
	d.groups[0].filesOK = false
	if s.physicalFork(ctx, in, raw) {
		t.Fatal("unavailable inode index")
	}
	if e := observe(128 * 8); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	if _, e := d.bufferTarget(nil); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	le.PutUint16(item[6:], 0)
	if e := observe(0); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}
