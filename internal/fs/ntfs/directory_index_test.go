package ntfs

import (
	"bytes"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// One resident leaf with a single one-character name followed by the
// sentinel. The length fields are little endian and relative to the node.
func nameLeaf() (geometry, record, []byte) {
	g := geometry{sector: 512, cluster: 4096, indexSize: 4096}
	b := make([]byte, 136)
	b[0], b[4], b[9], b[12] = filename, 1, 16, 1
	b[16], b[20], b[24] = 16, 120, 120
	b[32], b[38], b[40], b[42] = 61, 4, 88, 68
	b[48], b[54] = 28, 7
	b[112], b[113], b[114] = 1, 1, 'x'
	b[128], b[132] = 16, 2
	r := record{number: 28, seq: 7, flags: 3, attrs: []attribute{{kind: 0x90, name: "$I30", bytes: b, valuePos: 128}}}
	return g, r, b
}

func TestIndexNameHints(t *testing.T) {
	g, r, b := nameLeaf()
	expected := directoryKey{ref{61, 4}, name{ref{28, 7}, "x\x00"}, 160, nil}
	keys, ok := g.smallIndex(r)
	if !ok || len(keys) != 1 || keys[0] != expected {
		t.Fatal(keys, ok)
	}
	for _, i := range []int{0, 4, 8, 12, 13, 16, 20, 24, 28, 38, 40, 42, 44, 46, 48, 54, 112, 113, 120, 128, 130, 132, 134} {
		old := b[i]
		b[i] ^= 1
		if i == 38 {
			b[i] = 0
		}
		if i == 113 {
			b[i] = 4
		}
		if x, ok := g.smallIndex(r); ok || len(x) != 0 {
			t.Fatalf("changed byte %d accepted", i)
		}
		b[i] = old
	}
	for i, change := range []func(*record){
		func(d *record) { d.seq = 0 },
		func(d *record) { d.number = 11 },
		func(d *record) { d.flags = 1 },
		func(d *record) { d.flags = 2 },
		func(d *record) { d.base = 1 },
		func(d *record) { d.attrs[0].flags = 1 },
		func(d *record) { d.attrs[0].nonresident = true },
		func(d *record) { d.attrs[0].name = "$Other" },
		func(d *record) { d.attrs = append(d.attrs, d.attrs[0]) },
		func(d *record) { d.attrs = append(d.attrs, attribute{kind: attrList}) },
		func(d *record) { d.attrs = append(d.attrs, attribute{kind: 0xa0, name: "$I30"}) },
		func(d *record) { d.attrs = append(d.attrs, attribute{kind: bitmapAttr, name: "$I30"}) },
	} {
		_, v, _ := nameLeaf()
		change(&v)
		if keys, ok := g.smallIndex(v); ok || len(keys) != 0 {
			t.Fatal(i)
		}
	}
	// When the index page is smaller than a cluster, the unit count
	// is in sectors. An inconsistent count suppresses the hint.
	g.cluster = 16384
	if _, ok := g.smallIndex(r); ok {
		t.Fatal("invalid count")
	}
	b[12] = 8
	if _, ok := g.smallIndex(r); !ok {
		t.Fatal("sector count")
	}
	if indexUnit(1, 4096) != 4096 || indexUnit(244, 16384) != 4096 || indexUnit(0, 4096) != 0 || indexUnit(239, 4096) != 0 || indexUnit(3, 512) != 0 {
		t.Fatal("index size")
	}
}

func TestIndexNameLimits(t *testing.T) {
	g, r, b := nameLeaf()
	parent := make([]byte, 68)
	parent[0], parent[6], parent[64], parent[66] = 5, 1, 1, 'd'
	r.attrs = append(r.attrs, attribute{kind: filename, bytes: parent})
	d := disk{geometry: g, count: 100, parents: map[uint64]record{5: {number: 5, seq: 1}, 28: r}}
	d.collectNames(r)
	for _, flags := range []uint16{0, 1} {
		child := record{number: 61, seq: 4, flags: flags}
		links := d.indexLinks(child)
		if len(links) != 1 || links[0].Proven || links[0].Visibility != f.Unknown || links[0].Path != "d/x" {
			t.Fatal(links)
		}
		child.seq = 5
		if len(d.indexLinks(child)) != 0 {
			t.Fatal("stale file")
		}
		child.seq = 4
		child.attrs = []attribute{{kind: filename, bytes: make([]byte, 8)}}
		if len(d.indexLinks(child)) != 0 {
			t.Fatal("different parent")
		}
	}
	for i := 0; i < 129; i++ {
		d.collectNames(r)
	}
	b[32] = 62
	d.collectNames(r)
	if d.index.limited || d.index.skipped != 1 || len(d.index.byID[ref{61, 4}]) != 0 || len(d.index.byID[ref{62, 4}]) != 1 {
		t.Fatal("per-record limit")
	}
	for _, idx := range []indexNames{{count: 65536}, {bytes: 8 << 20}} {
		d.index = idx
		d.collectNames(r)
		if !d.index.limited || d.index.byID != nil {
			t.Fatal("cache limit")
		}
	}
	d.index = indexNames{}
	d.count = 62
	d.collectNames(r)
	if len(d.index.byID) != 0 {
		t.Fatal("outside table")
	}
}

func FuzzResidentIndex(fz *testing.F) {
	_, _, base := nameLeaf()
	fz.Add(base)
	fz.Add(base[:120])
	fz.Add([]byte{})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 65537 {
			return
		}
		g, r, _ := nameLeaf()
		original := bytes.Clone(b)
		r.attrs[0].bytes = b
		keys, ok := g.smallIndex(r)
		if !bytes.Equal(original, b) || !ok && len(keys) > 0 {
			t.Fatal("partial or changed")
		}
		if !ok {
			return
		}
		if len(b) < 48 || len(b)%8 != 0 || u16(b, len(b)-4) != 2 || u16(b, len(b)-8) != 16 {
			t.Fatal("missing sentinel")
		}
		pos := 0
		for _, k := range keys {
			at := k.at - r.attrs[0].valuePos
			if at < 32 || at <= pos || at+82+len(k.label.raw) > len(b)-16 || at%8 != 0 || k.id.index < 24 || k.id.seq == 0 ||
				k.label.parent != referenceFromRecord(&r) || string(b[at+82:at+82+len(k.label.raw)]) != k.label.raw ||
				reference(u64(b, at)) != k.id || len(k.label.raw) != int(b[at+80])*2 {
				t.Fatal(at, k)
			}
			pos = at
		}
	})
}
