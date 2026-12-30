package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func attrNodeTestData() (*disk, []byte) {
	d, _ := leafFixture()
	data := make([]byte, 8192)
	root := data[:1024]
	be.PutUint16(root[8:], 0x3ebe)
	be.PutUint64(root[48:], 130)
	be.PutUint16(root[56:], 2)
	be.PutUint16(root[58:], 1)
	for i := 0; i < 2; i++ {
		// Hash collisions must not merge distinct names.
		_, leaf := leafFixture()
		key := []byte{0x60 + byte(i), 1 + 128*byte(i)}
		hash := attrNameKey(key)
		be.PutUint32(root[64+i*8:], hash)
		be.PutUint32(root[68+i*8:], uint32(4-i))
		be.PutUint64(leaf[16:], uint64(4+i*2))
		if i == 0 {
			be.PutUint32(leaf, 3)
		} else {
			be.PutUint32(leaf[4:], 4)
		}
		be.PutUint32(leaf[80:], hash)
		copy(leaf[1016:], []byte{0, 1, 2, key[0], key[1], byte(i), 0, 0})
		sealLeaf(leaf)
		copy(data[2048+i*1024:], leaf)
	}
	sealLeaf(root)
	return d, data
}

func getAttrTree(ctx context.Context, d *disk, data []byte, blocks map[int64]int64) ([]attrEntry, error) {
	v, e := f.ReaderView("data", "test", bytes.NewReader(data), int64(len(data)), nil)
	if e != nil {
		return nil, e
	}
	d.m.View = v
	return d.attrTree(ctx, 130, blocks, data[:1024], 0)
}

func TestAttributeTree(t *testing.T) {
	d, data := attrNodeTestData()
	blocks := map[int64]int64{4: 2, 3: 3, 5: 7}
	entries, e := getAttrTree(t.Context(), d, data, blocks)
	if e != nil || len(entries) != 2 || len(blocks) != 1 || blocks[5] != 7 || entries[0].name == entries[1].name || entries[1].runs[0].Physical != 4093 {
		t.Fatal(entries, e, blocks)
	}
	for _, b := range []map[int64]int64{{4: 2}, {4: 2, 3: -1}, {4: 2, 3: 2}, {4: 3, 3: 2}} {
		if a, e := getAttrTree(t.Context(), d, data, b); e == nil || len(a) > 0 {
			t.Fatal(a, e)
		}
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if a, e := getAttrTree(stopped, d, data, map[int64]int64{4: 2, 3: 3}); !errors.Is(e, context.Canceled) || len(a) > 0 {
		t.Fatal(a, e)
	}
	for i, mutate := range []func([]byte, []byte, []byte){
		func(r, a, b []byte) { be.PutUint32(r[76:], 4) },
		func(r, a, b []byte) { be.PutUint32(r[68:], 0) },
		func(r, a, b []byte) { be.PutUint16(r[58:], 0) },
		func(r, a, b []byte) { be.PutUint16(r[58:], attrNodeLevels+1) },
		func(r, a, b []byte) { be.PutUint16(r[56:], 121) },
		func(r, a, b []byte) { be.PutUint16(r[56:], 0) },
		func(r, a, b []byte) { copy(b[1019:1021], a[1019:1021]) },
		func(r, a, b []byte) { a[3]++ },
		func(r, a, b []byte) { b[7]-- },
		func(r, a, b []byte) { b[55]++ },
		func(r, a, b []byte) { r[67]-- },
		func(r, a, b []byte) { r[75]++ },
		func(r, a, b []byte) { r[60]++ },
		func(r, a, b []byte) { a[86] |= 128 },
	} {
		raw := bytes.Clone(data)
		r, a, b := raw[:1024], raw[2048:3072], raw[3072:4096]
		mutate(r, a, b)
		sealLeaf(r)
		sealLeaf(a)
		sealLeaf(b)
		if out, e := getAttrTree(t.Context(), d, raw, map[int64]int64{4: 2, 3: 3}); e == nil || len(out) > 0 {
			t.Fatal(i, out, e)
		}
	}
	// Same name in another namespace is not a second user stream.
	second := data[3072:4096]
	copy(second[1019:1021], data[2048+1019:2048+1021])
	second[86] |= 2
	sealLeaf(second)
	out, e := getAttrTree(t.Context(), d, data, map[int64]int64{4: 2, 3: 3})
	if e != nil || len(out) != 2 || !out[0].user || out[1].user || out[1].name != "" || len(out[1].runs) != 0 {
		t.Fatal(e, out)
	}
}

func TestAttributeLeafSplitHole(t *testing.T) {
	d, b := leafFixture()
	be.PutUint16(b[60:], 1012)
	be.PutUint16(b[66:], 1012-88)
	b[62] = 1
	sealLeaf(b)
	list, e := d.attrLeaf(b, 130, 2048)
	if e != nil || len(list) != 1 || list[0].runs[0].Physical != 3068 {
		t.Fatal(e, list)
	}
	for _, pos := range []int{61, 62, 67, 59, 85} {
		raw := bytes.Clone(b)
		if pos == 62 {
			raw[pos] = 0
		} else {
			raw[pos] ^= 4
		}
		sealLeaf(raw)
		if a, e := d.attrLeaf(raw, 130, 2048); e == nil || len(a) != 0 {
			t.Fatal(pos, a, e)
		}
	}
}

func FuzzAttributeTree(t *testing.F) {
	_, seed := attrNodeTestData()
	t.Add([]byte{0, 0, 0})
	t.Add([]byte{3, 0, 255, 0, 255, 255})
	t.Add(seed[:80])
	t.Fuzz(func(t *testing.T, changes []byte) {
		if len(changes) > 1024 {
			return
		}
		d, raw := attrNodeTestData()
		for len(changes) >= 3 {
			at := int(u16(changes, 0)) % 4096
			raw[at] ^= changes[2]
			changes = changes[3:]
		}
		for _, at := range []int{0, 2048, 3072} {
			sealLeaf(raw[at : at+1024])
		}
		out, e := getAttrTree(t.Context(), d, raw, map[int64]int64{4: 2, 3: 3})
		if e != nil && len(out) != 0 {
			t.Fatal("partial tree")
		}
		for _, a := range out {
			if !a.user && (a.name != "" || len(a.runs) != 0) {
				t.Fatal("other namespace")
			}
			for _, r := range a.runs {
				if r.Physical < 2048+80 || r.Physical+r.Length > 4096 || r.Length != a.size || a.remote != 0 {
					t.Fatal(r)
				}
			}
		}
	})
}
