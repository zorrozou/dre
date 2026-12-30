package xfs

import (
	"bytes"
	"testing"
)

// Same name and DA hash, two different parent inodes. A user
// attribute of the same name must remain a distinct namespace.
func parentLeafFixture() (*disk, []byte) {
	d, b := leafFixture()
	d.parents = true
	be.PutUint16(b[56:], 3)
	be.PutUint16(b[58:], 48)
	be.PutUint16(b[60:], 976)
	be.PutUint16(b[64:], 104)
	be.PutUint16(b[66:], 976-104)
	for i, p := range []uint64{1<<32 | 2, 2<<32 | 1, 0} {
		ix := 80 + 8*i
		at := 976 + 16*i
		be.PutUint32(b[ix:], uint32('k')^uint32(p)^uint32(p>>32))
		be.PutUint16(b[ix+4:], uint16(at))
		b[ix+6] = 9
		if p == 0 {
			b[ix+6] = 1
		}
		be.PutUint16(b[at:], 12)
		b[at+2] = 1
		b[at+3] = 'k'
		be.PutUint64(b[at+4:], p)
		be.PutUint32(b[at+12:], uint32(5+i))
	}
	sealLeaf(b)
	return d, b
}

func TestParentLeafCollision(t *testing.T) {
	d, b := parentLeafFixture()
	rows, e := d.attrLeaf(b, 130, 2048)
	if e != nil || len(rows) != 3 {
		t.Fatal(rows, e)
	}
	if !rows[2].user || rows[2].parent != nil || rows[2].name != "xattr.user.k" || len(rows[2].runs) != 1 || rows[2].runs[0].Physical != 3060 {
		t.Fatal(rows[2])
	}
	clear(b)
	for i, want := range []uint64{1<<32 | 2, 2<<32 | 1} {
		r := rows[i]
		if r.parent == nil || r.user || r.name != "" || r.remote != 0 || len(r.runs) != 0 || r.parent.name != "k" || u64(r.parent.value[:], 0) != want || u32(r.parent.value[:], 8) != uint32(i+5) {
			t.Fatal(i, r)
		}
	}
	_, b = parentLeafFixture()
	// Distinct generations do not make duplicate parent/name pairs legal.
	copy(b[996:1004], b[980:988])
	sealLeaf(b)
	if rows, e = d.attrLeaf(b, 130, 2048); e == nil || len(rows) != 0 {
		t.Fatal("duplicate pointer")
	}
	_, b = parentLeafFixture()
	for _, pos := range []int{80, 86, 87, 977, 978, 979, 982, 987, 994, 995, 1001} {
		x := bytes.Clone(b)
		x[pos] ^= 1
		sealLeaf(x)
		if rows, e = d.attrLeaf(x, 130, 2048); e == nil || len(rows) != 0 {
			t.Fatal(pos, rows, e)
		}
	}
}

func FuzzParentLeaf(t *testing.F) {
	_, seed := parentLeafFixture()
	t.Add(seed)
	t.Add([]byte{})
	t.Add([]byte{128, 0, 0, 0})
	t.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 2048 {
			return
		}
		d, b := parentLeafFixture()
		copy(b, raw)
		sealLeaf(b)
		entries, err := d.attrLeaf(b, 130, 2048)
		if err != nil && len(entries) > 0 {
			t.Fatal("partial leaf")
		}
		for _, r := range entries {
			if r.parent != nil && (r.user || r.remote != 0 || r.size != 12 || r.parent.name == "" || len(r.runs) > 0) {
				t.Fatal("parent namespace")
			}
			if !r.user && (r.name != "" || len(r.runs) > 0) {
				t.Fatal("non-user stream")
			}
			for _, run := range r.runs {
				if run.Physical < 2048+80 || run.Physical+run.Length > 3072 || r.remote != 0 || run.Length != r.size {
					t.Fatal(run)
				}
			}
		}
	})
}
