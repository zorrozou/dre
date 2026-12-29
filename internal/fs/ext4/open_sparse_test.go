package ext4

import (
	"bytes"
	"testing"
)

// The allocation count stays constant while the file length grows
// by several sparse blocks. The final data block must not disappear.
func sparseEdit(a, b uint32) inode {
	v := fragmentedEdit()
	// [0,2), [2+a,3+a), [3+a+b,6+a+b)
	le.PutUint32(v.bytes[64:], 2+a)
	le.PutUint32(v.bytes[76:], 3+a+b)
	v.size += 4096 * (int64(a) + int64(b))
	return v
}

func TestSparseEditBoundaries(t *testing.T) {
	v := sparseEdit(4, 3)
	m, ok := readEditLayout(v, 4096)
	if !ok || m.n != 3 || m.blocks != 6 || m.end() != 13 {
		t.Fatal(m)
	}
	if _, _, ok := editSpan(v, 4096); ok {
		t.Fatal("sparse file treated as single span")
	}
	if (editLayout{}).end() != 0 || (editLayout{n: 5}).end() != 0 {
		t.Fatal("invalid count")
	}
	shorter := m
	shorter.n = 2
	shorter.blocks = 3
	if shorter.end() != 7 || !shorter.prefixOf(m) || m.prefixOf(shorter) {
		t.Fatal(shorter)
	}
	moved, ok := readEditLayout(sparseEdit(3, 4), 4096)
	if !ok || moved.prefixOf(m) || m.prefixOf(moved) {
		t.Fatal("hole moved")
	}
	for _, change := range []func(*inode){
		func(x *inode) { le.PutUint32(x.bytes[52:], 1) },
		func(x *inode) { le.PutUint32(x.bytes[64:], 1) },
		func(x *inode) { le.PutUint32(x.bytes[64:], 10) },
		func(x *inode) { le.PutUint16(x.bytes[68:], 0x8001) },
		func(x *inode) { le.PutUint32(x.bytes[72:], 601) },
		func(x *inode) { le.PutUint32(x.bytes[28:], 13*8) },
		func(x *inode) { x.size += 4096 },
		func(x *inode) { x.size -= 4096 },
	} {
		x := v
		x.bytes = bytes.Clone(v.bytes)
		change(&x)
		if _, ok := readEditLayout(x, 4096); ok {
			t.Fatal("unproved root", x)
		}
	}
	if _, ok := readEditLayout(sparseEdit(500, 6), 4096); !ok {
		t.Fatal("exact block bound")
	}
	if _, ok := readEditLayout(sparseEdit(500, 7), 4096); ok {
		t.Fatal("sparse allocation beyond bound")
	}
}

func FuzzSparseEditRoot(f *testing.F) {
	for _, seed := range [][2]uint16{{0, 0}, {1, 1}, {0, 506}, {3, 504}, {500, 6}, {65535, 65535}} {
		f.Add(seed[0], seed[1], int8(0))
	}
	f.Fuzz(func(t *testing.T, a, b uint16, delta int8) {
		v := sparseEdit(uint32(a), uint32(b))
		v.size += int64(delta) * 4096
		result, ok := readEditLayout(v, 4096)
		expected := 6 + int64(a) + int64(b)
		if ok != (delta == 0 && expected <= maxOrphanBlocks) || ok && (result.end() != expected || result.blocks != 6) {
			t.Fatal(a, b, delta, ok, result)
		}
	})
}
