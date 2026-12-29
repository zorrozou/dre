package xfs

import (
	"bytes"
	"context"
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"hash/crc32"
	"testing"
)

func leafFixture() (*disk, []byte) {
	d := &disk{geometry: geometry{block: 1024, meta: make([]byte, 16)}, m: f.Member{ID: "data", Size: 8192}}
	b := make([]byte, 1024)
	be.PutUint16(b[8:], 0x3bee)
	be.PutUint64(b[16:], 4)
	be.PutUint64(b[48:], 130)
	be.PutUint16(b[56:], 1)
	be.PutUint16(b[58:], 8)
	be.PutUint16(b[60:], 1016)
	be.PutUint16(b[64:], 88)
	be.PutUint16(b[66:], 1016-88)
	be.PutUint32(b[80:], 'k')
	be.PutUint16(b[84:], 1016)
	b[86] = 1
	copy(b[1016:], []byte{0, 2, 1, 'k', 0, 255, 0, 0})
	return d, b
}

func sealLeaf(b []byte) {
	clear(b[12:16])
	le.PutUint32(b[12:], crc32.Checksum(b, table))
}

func TestLeafFreeMap(t *testing.T) {
	d, b := leafFixture()
	check := func(accept bool) {
		t.Helper()
		sealLeaf(b)
		list, err := d.attrLeaf(b, 130, 2048)
		if !accept {
			if err == nil || len(list) != 0 {
				t.Fatal(list, err)
			}
			return
		}
		if err != nil || len(list) != 1 || list[0].name != "xattr.user.k" || len(list[0].runs) != 1 || list[0].runs[0].Physical != 3068 || list[0].size != 2 {
			t.Fatal(list, err)
		}
	}
	check(true)
	be.PutUint16(b[66:], 1016-88-4)
	check(false)
	b[62] = 1
	check(true)
	be.PutUint16(b[68:], 1012)
	be.PutUint16(b[70:], 4)
	check(true)
	be.PutUint16(b[68:], 1008)
	check(false)
	be.PutUint16(b[68:], 1016)
	check(false)
	be.PutUint16(b[68:], 84)
	check(false)
}

func TestLeafAllocation(t *testing.T) {
	d, b := leafFixture()
	d.agblocks = 8
	d.blocks = 8
	d.agbits = 3
	d.ags = 1
	d.groups = []ag{{filesOK: true, spaceOK: true, system: []region{{0, 2}}, shared: []region{{3, 5}}, extents: []region{{6, 7}}}}
	for i := int64(0); i < 8; i++ {
		if d.attrOwned(130, 3, i) != (i == 2 || i == 5 || i == 7) {
			t.Fatal(i)
		}
	}
	d.rmap = true
	if d.attrOwned(130, 3, 2) {
		t.Fatal("missing owner")
	}
	g := &d.groups[0]
	g.owners = &ownerTable{attributes: []reverseExtent{{region{2, 3}, 130, attrMap | 3}, {region{5, 7}, 130, attrMap | 4}}}
	if !d.attrOwned(130, 3, 2) || !d.attrOwned(130, 4, 5) || d.attrOwned(130, 5, 6) || d.attrOwned(130, 3, 3) || d.attrOwned(131, 3, 2) || d.attrOwned(130, 2, 2) {
		t.Fatal("reverse claims")
	}
	g.mapUnknown = true
	if d.attrOwned(130, 4, 5) {
		t.Fatal("incomplete map")
	}
	g.mapUnknown = false
	g.refUnknown = true
	if d.attrOwned(130, 4, 5) {
		t.Fatal("incomplete reference counts")
	}
	g.refUnknown = false
	g.mismatches = []shareMismatch{{region: region{5, 6}, files: 1, refs: 2}}
	if d.attrOwned(130, 4, 5) {
		t.Fatal("mismatch")
	}
	d.rmap = false
	a := &attributeFork{format: extents, count: 1, raw: make([]byte, 32)}
	in := inode{number: 130, attr: a, format: extents, count: 1, body: make([]byte, 16)}
	be.PutUint64(a.raw[8:], 2<<21|1)
	be.PutUint64(in.body[8:], 2<<21|1)
	if _, e := d.attrBlocks(t.Context(), in); e == nil {
		t.Fatal("data reuse")
	}
	in.count = 0
	a.count = 2
	be.PutUint64(a.raw[16:], 1<<9)
	be.PutUint64(a.raw[24:], 2<<21|1)
	if _, e := d.attrBlocks(t.Context(), in); e == nil {
		t.Fatal("attribute alias")
	}
	a.count = 1
	a.raw[0] = 128
	if _, e := d.attrBlocks(t.Context(), in); e == nil {
		t.Fatal("unwritten extent")
	}
	a.raw[0] = 0
	if got, e := d.attrBlocks(t.Context(), in); e != nil || len(got) != 1 || got[0] != 2 {
		t.Fatal(got, e)
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := d.attrBlocks(stopped, in); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	d.m.View, _ = f.ReaderView("data", "test", bytes.NewReader(b), 1024, nil)
	if r, e := d.valueBlock(t.Context(), 130, -1, f.Span{Length: 5}); e != nil || r.State != f.Missing {
		t.Fatal(r, e)
	}
}

func FuzzV5AttrLeaf(t *testing.F) {
	_, seed := leafFixture()
	t.Add(seed)
	t.Add([]byte("XARM"))
	t.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			return
		}
		d, b := leafFixture()
		copy(b, data)
		sealLeaf(b)
		entries, err := d.attrLeaf(b, 130, 2048)
		if err != nil && len(entries) > 0 {
			t.Fatal("partial table")
		}
		for _, e := range entries {
			if !e.user && (e.name != "" || len(e.runs) > 0) {
				t.Fatal("namespace")
			}
			for _, r := range e.runs {
				if r.Physical < 2048+80 || r.Physical+r.Length > 3072 || r.Length != e.size || e.remote != 0 {
					t.Fatal(r)
				}
			}
		}
	})
}
