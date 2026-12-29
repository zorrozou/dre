package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Build a target split over three unrelated 512-byte blocks. The
// kernel need not reproduce a specific fragmented layout for the test.
func targetFixture(t *testing.T) (*disk, inode, []byte) {
	t.Helper()
	const unit = 512
	const n = 32
	b := make([]byte, 128*unit)
	d := &disk{geometry: geometry{block: unit, sector: unit, blocks: 128, agblocks: 128, ags: 1, agbits: 7, inodeSize: 512, inopb: 1, logstart: 96, logblocks: 24, meta: make([]byte, 16)},
		groups: []ag{{filesOK: true, spaceOK: true, system: []region{{0, 4}}}},
		m:      f.Member{ID: "data", Size: int64(len(b))}, logHead: 1<<32 | 19}
	in := inode{number: n, mode: symbolicLink, format: extents, count: 3, body: make([]byte, 48), size: 1023}
	for i, at := range []int{10, 18, 25} {
		be.PutUint64(in.body[i*16:], uint64(i)<<9)
		be.PutUint64(in.body[i*16+8:], uint64(at)<<21|1)
		page := b[unit*at : unit*(at+1)]
		offset := i * (unit - linkHeader)
		size := min(int(in.size)-offset, unit-linkHeader)
		copy(page, []byte("XSLM"))
		be.PutUint32(page[4:], uint32(offset))
		be.PutUint32(page[8:], uint32(size))
		be.PutUint64(page[32:], n)
		be.PutUint64(page[40:], uint64(at))
		be.PutUint64(page[48:], 1<<32|9)
		copy(page[linkHeader:], bytes.Repeat([]byte{byte(i + 97)}, size))
		sealLeaf(page)
	}
	view, err := f.ReaderView("data", "test", bytes.NewReader(b), int64(len(b)), nil)
	if err != nil {
		t.Fatal(err)
	}
	d.m.View = view
	return d, in, b
}

func TestLinkTargetExtents(t *testing.T) {
	d, in, b := targetFixture(t)
	ctx := t.Context()
	check := func(middle f.State) {
		t.Helper()
		r, e := d.targetRuns(ctx, in)
		if e != nil || len(r) != 3 {
			t.Fatal(r, e)
		}
		for i, state := range []f.State{f.Data, middle, f.Data} {
			at := []int64{10, 18, 25}[i]*512 + 56
			if r[i].State != state || r[i].Offset != int64(i)*456 || r[i].Length != min(int64(456), 1023-r[i].Offset) {
				t.Fatal(r)
			}
			if state == f.Data && (r[i].Physical != at || r[i].Member != "data") {
				t.Fatal("address", r)
			}
			if state == f.Missing && (r[i].Physical != 0 || r[i].Member != "" || r[i].Reason == "") {
				t.Fatal("gap", r)
			}
		}
	}
	check(f.Data)
	g := &d.groups[0]
	for _, item := range []*[]region{&g.system, &g.extents, &g.shared} {
		saved := *item
		*item = []region{{18, 19}}
		check(f.Missing)
		*item = saved
	}
	b[18*512+80] ^= 1
	check(f.Missing)
	b[18*512+80] ^= 1
	check(f.Data)
	d.rmap = true
	g.owners = &ownerTable{file: []reverseExtent{
		{region{10, 11}, 32, 0}, {region{18, 19}, 32, 1}, {region{25, 26}, 32, 2},
	}}
	check(f.Data)
	g.owners.file[1].region = region{19, 20}
	check(f.Missing)
	for _, modify := range []func(*inode){
		func(in *inode) { in.size = 0 }, func(in *inode) { in.size = 1024 },
		func(in *inode) { in.count = 2 }, func(in *inode) { in.count = 4 },
		func(in *inode) { in.realtime = true }, func(in *inode) { in.format = btree },
		func(in *inode) { in.body[0] = 128 },
		func(in *inode) { be.PutUint64(in.body[16:], 3<<9) },
		func(in *inode) { be.PutUint64(in.body[24:], 10<<21|1) },
		func(in *inode) { be.PutUint64(in.body[40:], 96<<21|1) },
	} {
		bad := in
		bad.body = bytes.Clone(in.body)
		modify(&bad)
		if r, e := d.targetRuns(ctx, bad); e == nil || len(r) != 0 {
			t.Fatal(r, e)
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := d.targetRuns(stopped, in); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestLinkTargetLocal(t *testing.T) {
	d, in, _ := targetFixture(t)
	in.format = local
	in.body = []byte{'.', '.', '/', 255, 0}
	in.size, in.count = 4, 0
	r, e := d.targetRuns(t.Context(), in)
	if e != nil || len(r) != 1 || r[0].Physical != 32*512+176 || r[0].Length != 4 {
		t.Fatal(r, e)
	}
	for _, size := range []int64{5, 6, -1} {
		in.size = size
		if _, e := d.targetRuns(t.Context(), in); e == nil {
			t.Fatal(size)
		}
	}
}

func FuzzLinkPage(t *testing.F) {
	t.Add([]byte("XSLM"), int64(0), int64(456))
	t.Add([]byte{}, int64(-1), int64(1))
	t.Fuzz(func(t *testing.T, data []byte, offset, size int64) {
		if len(data) > 2048 {
			return
		}
		d, _, b := targetFixture(t)
		page := b[10*512 : 11*512]
		copy(page, data)
		sealLeaf(page)
		if d.validLinkPage(page, 32, 10*512, f.Span{Offset: offset, Length: size}) {
			if offset < 0 || size <= 0 || size > 456 || offset+size > 1023 || bytes.IndexByte(page[56:56+size], 0) >= 0 {
				t.Fatal(offset, size)
			}
		}
	})
}
