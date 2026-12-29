package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
)

// Two data pages, one active entry on each, one stale item in the
// index. Only the first page was logged. Byte range [128,384) of
// that page is absent and entirely inside a tagged free region.
func tinyLeaf() (*disk, [][]byte, [][]byte) {
	d, h, a, z := dirImage()
	le.PutUint16(h[4:], leafDataType<<11)
	copy(a, "XDD3")
	be.PutUint16(a[48:], 112)
	be.PutUint16(a[50:], 400)
	be.PutUint16(a[112:], 0xffff)
	be.PutUint16(a[114:], 400)
	clear(z)
	be.PutUint16(z[126:], 112)
	tag := bytes.Clone(h)
	le.PutUint16(tag[4:], leafIndexType<<11)
	le.PutUint64(tag[8:], 104)
	head, end := make([]byte, 128), make([]byte, 128)
	be.PutUint16(head[8:], 0x3df1)
	be.PutUint64(head[16:], 104)
	copy(head[32:], d.meta)
	be.PutUint64(head[48:], 224)
	be.PutUint16(head[56:], 5)
	be.PutUint16(head[58:], 1)
	for i, n := range []uint32{46, 8, 97, 12, 98, 72, 105, 0, 5934, 10} {
		be.PutUint32(head[64+4*i:], n)
	}
	be.PutUint16(end[120:], 400)
	be.PutUint16(end[122:], 432)
	be.PutUint32(end[124:], 2)
	return d, [][]byte{h, a, z}, [][]byte{tag, head, end}
}

func readTinyLeaf(ctx context.Context, d *disk, data, index [][]byte, stamp uint64, slots map[uint32]uint32) ([]entry, error) {
	if err := d.rememberLeaf(ctx, dirVersion{stamp, 51200}, leafDataType, data); err != nil {
		return nil, err
	}
	if err := d.rememberLeaf(ctx, dirVersion{8, 53248}, leafIndexType, index); err != nil {
		return nil, err
	}
	return d.leafNames(ctx, inode{number: 224, lsn: 8}, 128, []int64{51200, 52224}, 53248, slots)
}

func TestLeafEvidence(t *testing.T) {
	ctx := context.Background()
	d, data, index := tinyLeaf()
	slots := map[uint32]uint32{}
	rows, e := readTinyLeaf(ctx, d, data, index, 8, slots)
	if e != nil || len(rows) != 1 || rows[0] != (entry{number: 309, name: "a", kind: 1}) || len(slots) != 4 || slots[98] != 72 {
		t.Fatal(rows, slots, e)
	}
	// Neither a second image nor a page from a different stamp is a substitute.
	if _, e = readTinyLeaf(ctx, d, data, index, 8, nil); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	d, data, index = tinyLeaf()
	if _, e = readTinyLeaf(ctx, d, data, index, 7, nil); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
	d, data, index = tinyLeaf()
	d.dirPages = map[dirVersion]*history.Buffer{{8, 51200}: nil}
	if _, e = readTinyLeaf(ctx, d, data, index, 8, nil); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	d, data, index = tinyLeaf()
	d.leafBytes = leafMemory - d.dirBlock
	if _, e = readTinyLeaf(ctx, d, data, index, 8, nil); !errors.Is(e, f.ErrGap) || !d.leafLimit || d.leafPages != nil {
		t.Fatal(e)
	}
	d, data, index = tinyLeaf()
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = readTinyLeaf(c, d, data, index, 8, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestLeafCoverage(t *testing.T) {
	ctx := context.Background()
	for i, at := range [][3]int{
		{0, 1, 0}, {0, 1, 15}, {0, 1, 39}, {0, 1, 47}, {0, 1, 49}, {0, 1, 51},
		{0, 1, 53}, {0, 1, 55}, {0, 1, 57}, {0, 1, 59}, {0, 1, 71}, {0, 1, 87},
		{0, 1, 105}, {0, 1, 111}, {0, 1, 112}, {0, 1, 115}, {0, 2, 127},
		{1, 1, 7}, {1, 1, 9}, {1, 1, 11}, {1, 1, 23}, {1, 1, 47}, {1, 1, 55},
		{1, 1, 57}, {1, 1, 59}, {1, 1, 63}, {1, 1, 75}, {1, 1, 79}, {1, 1, 95},
		{1, 2, 121}, {1, 2, 123}, {1, 2, 127},
	} {
		d, a, b := tinyLeaf()
		[][][]byte{a, b}[at[0]][at[1]][at[2]] ^= 1
		if r, e := readTinyLeaf(ctx, d, a, b, 8, nil); e == nil || len(r) != 0 {
			t.Fatal(i, at, r, e)
		}
	}
	// Dropping an entry and decrementing the active count leaves
	// unaccounted bytes on the logged page.
	d, a, b := tinyLeaf()
	copy(b[1][72:], b[1][80:104])
	be.PutUint16(b[1][56:], 4)
	if _, e := readTinyLeaf(ctx, d, a, b, 8, nil); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	// Collision with an unseen row suppresses the hint and makes
	// a retirement decision impossible.
	for _, proof := range []bool{false, true} {
		d, a, b := tinyLeaf()
		be.PutUint32(b[1][80:], 97)
		var slots map[uint32]uint32
		if proof {
			slots = make(map[uint32]uint32)
		}
		if r, e := readTinyLeaf(ctx, d, a, b, 8, slots); len(r) != 0 || proof != (e != nil) {
			t.Fatal(r, e)
		}
	}
}

func TestLeafFrames(t *testing.T) {
	current := []entry{{number: 310, name: "b", kind: 1, slot: 72}}
	rows := []entry{{number: 309, name: "a", kind: 1}}
	slots := map[uint32]uint32{46: 8, 5934: 10, 97: 12, 98: 72}
	if v := firstPage(current, rows, slots, 512); len(v) != 1 || v["a"] != 309 || v["b"] != 0 {
		t.Fatal(v)
	}
	for _, bad := range [][]entry{nil, {rows[0], rows[0]}, {{number: 309, name: "a", kind: 2}}, {{number: 310, name: "b", kind: 1}}, {rows[0], {number: 309, name: "b", kind: 1}}} {
		if firstPage(current, bad, slots, 512) != nil {
			t.Fatal(bad)
		}
	}
	slots[98]++
	if firstPage(current, rows, slots, 512) != nil {
		t.Fatal("moved surviving slot")
	}
	slots[98]--
	slots[97] = 74
	if firstPage(current, rows, slots, 512) != nil {
		t.Fatal("unseen page")
	}
	delete(slots, 97)
	if firstPage(current, nil, slots, 512) == nil {
		t.Fatal("terminal")
	}
}

func testLeafImage(stamp uint64, ids map[string]uint64) leafImage {
	img := leafImage{stamp: stamp, first: ids, slots: map[uint32]uint32{}}
	for k := range ids {
		img.slots[directoryHash(k)] = uint32(k[0])
	}
	return img
}

func TestLeafRetirement(t *testing.T) {
	img := testLeafImage
	seq := []leafImage{img(3, map[string]uint64{"u": 6}), img(2, map[string]uint64{"u": 6, "a": 7}), img(1, map[string]uint64{"u": 6, "b": 7})}
	v := inode{body: make([]byte, 24)}
	h := []inode{{lsn: 5}, {lsn: 4}, {lsn: 3}, {lsn: 2}, {lsn: 1, links: 1}}
	x, w := terminalLeafChange(seq)
	if x.number != 7 || w.proof(v, h) == "" {
		t.Fatal("matched stamps")
	}
	for _, wrong := range []leafRetirement{{}, {before: 0, changed: 2, unlinked: 3}, {before: 2, changed: 2, unlinked: 3}, {before: 1, changed: 3, unlinked: 3}, {before: 1, changed: 2, unlinked: 4}} {
		if wrong.proof(v, h) != "" {
			t.Fatal(wrong)
		}
	}
	if w.proof(v, h[:4]) != "" {
		t.Fatal("short history")
	}
	h[4].links = 2
	if w.proof(v, h) != "" {
		t.Fatal("additional link")
	}
	seq[2] = img(1, map[string]uint64{"u": 6, "b": 7, "a": 7})
	x, w = terminalLeafChange(seq)
	if x.number != 7 || !w.twoLinks || w.proof(v, h) == "" {
		t.Fatal("two names")
	}
	v.body[23] = 1
	if w.proof(v, h) != "" {
		t.Fatal("nonempty slot")
	}
	for _, bad := range []map[string]uint64{nil, {"u": 6, "a": 7}, {"u": 6, "a": 7, "b": 8}, {"u": 6, "b": 7, "c": 7}, {"u": 5, "b": 7}, {"b": 7}, {"u": 6, "a": 7, "b": 7, "c": 7}} {
		seq[2] = img(1, bad)
		if x, _ := terminalLeafChange(seq); x.number != 0 {
			t.Fatal(bad)
		}
	}
	seq[2] = img(1, map[string]uint64{"u": 6, "b": 7, "a": 7})
	seq[2].slots[97]++
	if x, _ := terminalLeafChange(seq); x.number != 0 {
		t.Fatal("moved link")
	}
}

func TestLeafReplacement(t *testing.T) {
	img := testLeafImage
	live := map[string]uint64{"u": 6, "a": 8}
	seq := []leafImage{img(3, live), img(2, map[string]uint64{"u": 6, "a": 7, "b": 8}), img(1, map[string]uint64{"u": 6, "a": 7, "b": 8, "k": 55})}
	x, w := replacedLeaf(5, live, seq)
	if x.number != 7 || w.swap == nil || w.swap.replacement != 8 || w.before != 1 || w.changed != 2 || w.unlinked != 3 {
		t.Fatal(x, w)
	}
	for i := range seq {
		tmp := seq[i]
		seq[i] = leafImage{}
		if v, _ := replacedLeaf(5, live, seq); v.number != 0 {
			t.Fatal("missing frame", i)
		}
		seq[i] = tmp
	}
	for _, bad := range []map[string]uint64{nil, {"u": 6, "a": 7}, {"u": 6, "a": 7, "b": 7}, {"u": 6, "a": 8, "b": 7}, {"u": 5, "a": 7, "b": 8}, {"u": 6, "a": 7, "b": 8, "z": 8}} {
		seq[1] = img(2, bad)
		if v, _ := replacedLeaf(5, live, seq); v.number != 0 {
			t.Fatal(bad)
		}
	}
}

func FuzzLeafEvidence(fz *testing.F) {
	fz.Add([]byte{})
	fz.Add([]byte{1, 2, 41, 6, 0, 3, 23, 16})
	fz.Fuzz(func(t *testing.T, p []byte) {
		if len(p) > 256 {
			return
		}
		d, a, b := tinyLeaf()
		for ; len(p) >= 3; p = p[3:] {
			part := [][][]byte{a, b}[p[0]&1][(p[0]>>1)%3]
			part[int(p[1])%len(part)] ^= p[2]
		}
		rows, err := readTinyLeaf(context.Background(), d, a, b, 8, nil)
		if err != nil && len(rows) > 0 {
			t.Fatal("partial result")
		}
		for _, r := range rows {
			if r.kind != 1 || r.number == 0 || r.name == "" {
				t.Fatal(r)
			}
		}
	})
}
