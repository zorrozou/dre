package xfs

import (
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func sealAttrBmap(b []byte) {
	clear(b[64:68])
	le.PutUint32(b[64:], crc32.Checksum(b, table))
}

// Attribute mapping blocks 2, 3 and 4 map two distant payloads. The
// low keys and sibling links are checked in different address spaces.
func attrBmapTestData() (*disk, inode, []byte) {
	d, _ := leafFixture()
	d.agbits, d.ags, d.blocks, d.agblocks = 3, 1, 8, 8
	d.groups = []ag{{filesOK: true, spaceOK: true, system: []region{{0, 2}}}}
	raw := make([]byte, 36)
	be.PutUint16(raw, 2)
	be.PutUint16(raw[2:], 1)
	be.PutUint64(raw[20:], 2)
	in := inode{number: 130, format: extents, attr: &attributeFork{format: btree, count: 2, raw: raw}}
	buf := make([]byte, 8192)
	for i := 2; i <= 4; i++ {
		page := buf[i*1024 : (i+1)*1024]
		copy(page, "BMA3")
		be.PutUint16(page[6:], 1)
		be.PutUint64(page[8:], math.MaxUint64)
		be.PutUint64(page[16:], math.MaxUint64)
		be.PutUint64(page[24:], uint64(i*2))
		be.PutUint64(page[56:], 130)
		switch i {
		case 2:
			be.PutUint16(page[4:], 1)
			be.PutUint16(page[6:], 2)
			be.PutUint64(page[80:], 7)
			pointers := page[72+((1024-72)/16)*8:]
			be.PutUint64(pointers, 3)
			be.PutUint64(pointers[8:], 4)
		case 3:
			be.PutUint64(page[16:], 4)
			be.PutUint64(page[80:], 6<<21|1)
		case 4:
			be.PutUint64(page[8:], 3)
			be.PutUint64(page[72:], 7<<9)
			be.PutUint64(page[80:], 5<<21|1)
		}
		sealAttrBmap(page)
	}
	return d, in, buf
}

func readAttrBmap(ctx context.Context, d *disk, in inode, buf []byte) (map[int64]int64, error) {
	var e error
	d.m.View, e = f.ReaderView("data", "test", bytes.NewReader(buf), int64(len(buf)), nil)
	if e != nil {
		return nil, e
	}
	return d.attrBlocks(ctx, in)
}

func TestAttrBmap(t *testing.T) {
	d, in, b := attrBmapTestData()
	check := func(pass bool) {
		t.Helper()
		blocks, e := readAttrBmap(t.Context(), d, in, b)
		if !pass {
			if e == nil || len(blocks) != 0 {
				t.Fatal(blocks, e)
			}
			return
		}
		if e != nil || len(blocks) != 2 || blocks[0] != 6 || blocks[7] != 5 {
			t.Fatal(blocks, e)
		}
	}
	check(true)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := readAttrBmap(stopped, d, in, b); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	g := &d.groups[0]
	g.extents = []region{{2, 3}}
	check(false)
	g.extents = nil
	g.shared = []region{{3, 4}}
	check(false)
	g.shared = nil
	g.mapUnknown = true
	check(false)
	g.mapUnknown = false
	d.rmap = true
	check(false)
	g.owners = &ownerTable{attributes: []reverseExtent{
		{region{2, 5}, 130, attrMap | treeMap},
		{region{5, 6}, 130, attrMap | 7},
		{region{6, 7}, 130, attrMap},
	}}
	check(true)
	if d.attrOwned(130, 0, 2) || d.attrClaim(130, 0, 6, true) {
		t.Fatal("mixed owner types")
	}
	g.owners.attributes[0].owner++
	check(false)
	g.owners.attributes[0].owner--
	g.owners.attributes[0].offset = attrMap
	check(false)
	g.owners.attributes[0].offset = attrMap | treeMap
	check(true)
	// A data fork tree cannot reuse the same pages, including the
	// corresponding BMA3 root. A regular extent cannot overlap either.
	d.rmap = false
	in.body = bytes.Clone(in.attr.raw)
	in.count = 2
	in.format = btree
	check(false)
	in.format = extents
	in.count = 1
	in.body = make([]byte, 16)
	for _, block := range []uint64{2, 3, 4, 5, 6, 7} {
		be.PutUint64(in.body[8:], block<<21|1)
		check(block == 7)
	}
	in.count = 0
	in.attr.count = 3
	check(false)
	in.attr.count = attrBlockLimit + 1
	check(false)
	in.attr.count = 2
	for _, at := range []int{1, 3, 11, 27} {
		in.attr.raw[at] ^= 1
		check(false)
		in.attr.raw[at] ^= 1
	}
	for _, change := range [][3]int{
		{2, 5, 1}, {2, 7, 128}, {2, 23, 1}, {2, 31, 1}, {2, 55, 1}, {2, 63, 1}, {2, 68, 1},
		{2, 87, 1}, {2, 72 + 59*8 + 7, 1}, {2, 72 + 59*8 + 15, 7},
		{3, 23, 1}, {4, 15, 1}, {3, 72, 128}, {3, 87, 1}, {4, 78, 2}, {4, 85, 32},
	} {
		block, pos, x := change[0], change[1], byte(change[2])
		page := b[1024*block : 1024*(block+1)]
		page[pos] ^= x
		sealAttrBmap(page)
		check(false)
		page[pos] ^= x
		sealAttrBmap(page)
	}
	check(true)
}

func FuzzAttributeMapping(t *testing.F) {
	t.Add([]byte{0, 1, 1})
	t.Add([]byte{0, 0, 0})
	t.Add([]byte{8, 87, 1, 4, 80, 255})
	t.Fuzz(func(t *testing.T, delta []byte) {
		if len(delta) > 1024 {
			return
		}
		d, in, buf := attrBmapTestData()
		for len(delta) >= 3 {
			at := int(u16(delta, 0)) % (36 + 3072)
			if at < 36 {
				in.attr.raw[at] ^= delta[2]
			} else {
				buf[2048+at-36] ^= delta[2]
			}
			delta = delta[3:]
		}
		for off := 2048; off < 5120; off += 1024 {
			sealAttrBmap(buf[off : off+1024])
		}
		results, e := readAttrBmap(t.Context(), d, in, buf)
		if e != nil && len(results) > 0 {
			t.Fatal("partial mapping")
		}
		for i, b := range results {
			if i < 0 || i >= 1<<32 || b >= 8 || b == 0 {
				t.Fatal(i, b)
			}
		}
	})
}
