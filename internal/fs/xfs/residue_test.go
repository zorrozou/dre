package xfs

import (
	"testing"
)

func TestResidualMap(t *testing.T) {
	d := disk{geometry: geometry{ags: 1, agbits: 8, agblocks: 256, block: 4096, blocks: 256, logstart: 200, logblocks: 8},
		groups: []ag{{spaceOK: true, extents: []region{{10, 20}, {25, 31}, {199, 209}}}}}
	d.m.ID = "data"
	put := func(b []byte, logical, start, n uint64) {
		be.PutUint64(b, logical<<9)
		be.PutUint64(b[8:], start<<21|n)
	}
	sample := func() inode {
		b := make([]byte, 64)
		put(b, 0, 25, 2)
		put(b[16:], 2, 11, 5)
		return inode{number: 126, format: extents, gen: 5, birth: 100, lsn: 22, body: b}
	}
	runs, ok := d.staleExtents(sample())
	if !ok || len(runs) != 2 || runs[0].Physical != 25*4096 || runs[1].Physical != 11*4096 || runs[1].Offset != 8192 {
		t.Fatal(runs)
	}
	for _, mut := range []func(*inode){
		func(v *inode) { put(v.body[16:], 1, 11, 5) },
		func(v *inode) { put(v.body[16:], 3, 11, 5) },
		func(v *inode) { put(v.body[16:], 2, 26, 1) },
		func(v *inode) { put(v.body[16:], 2, 199, 2) },
		func(v *inode) { put(v.body[16:], 2, 19, 2) },
		func(v *inode) { put(v.body[16:], 2, 11, 0) },
		func(v *inode) { put(v.body[16:], 2, 256, 1) },
		func(v *inode) { v.body[0] = 128 }, func(v *inode) { v.birth = 0 },
		func(v *inode) { v.format = btree }, func(v *inode) { v.lsn = 0 },
		func(v *inode) { v.size = 1 }, func(v *inode) { v.links = 1 },
		func(v *inode) { v.mode = regular }, func(v *inode) { v.count = 1 },
	} {
		in := sample()
		mut(&in)
		if _, ok := d.staleExtents(in); ok {
			t.Fatal("accepted ambiguous fork")
		}
	}
	d.groups[0].spaceOK = false
	if _, ok := d.staleExtents(sample()); ok {
		t.Fatal("no allocation proof")
	}
}

func TestResidualMethods(t *testing.T) {
	for _, names := range [][]string{nil, {"other"}, {"backup", "backup"}, {"backup", "standard"}, {"backup", "residue"}, {"backup", "residue-trim"}, {"residue", "residue"}, {"residue", "residue-trim"}} {
		if _, e := (Driver{}).SelectMethods(names); e == nil {
			t.Fatal(names)
		}
	}
	for _, names := range [][]string{{"backup"}, {"standard"}, {"residue"}, {"standard", "residue-trim"}} {
		if _, e := (Driver{}).SelectMethods(names); e != nil {
			t.Fatal(e)
		}
	}
}
