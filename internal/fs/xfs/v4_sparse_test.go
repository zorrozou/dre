package xfs

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Build an independent single-leaf index. Its first two records are in
// page zero. A third address may be directed to any page, including one
// mapped after a gap. Only logical addresses appear in this index.
func sparseLeafFixture(size int, mask uint16, count, target int) ([]int64, []byte) {
	data := make([]int64, count)
	b := modelV4Leaf(size, []uint32{2, 4, uint32(target*size/8 + 6)}, 0)
	be.PutUint32(b[size-4:], uint32(count))
	for i := range data {
		value := uint16(0xffff)
		if mask&(1<<i) != 0 {
			data[i] = int64((count + 1 - i) * size)
			value = uint16((i + 1) * 8)
		}
		be.PutUint16(b[size-4-2*(count-i):], value)
	}
	return data, b
}

func TestV4SparseLeaf(t *testing.T) {
	for _, size := range []int{512, 1024, 2048, 4096, 8192, 16384, 32768, 65536} {
		data, b := sparseLeafFixture(size, 0x89, 8, 7)
		out, e := decodeV4Leaf(t.Context(), b, 1024, data)
		if e != nil || out.ref.LogicalPages != 8 || out.ref.Pages != 3 || out.owners[1] != nil || out.owners[7][48] != 12 {
			t.Fatal(size, e)
		}
		bad := func() {
			t.Helper()
			a, e := decodeV4Leaf(t.Context(), b, 1024, data)
			if !errors.Is(e, f.ErrCorrupt) || a.owners != nil {
				t.Fatal(size, e)
			}
		}
		for i := range data {
			pos := size - 4 - 2*(8-i)
			old := u16(b, pos)
			if old == 65535 {
				be.PutUint16(b[pos:], 0)
			} else {
				be.PutUint16(b[pos:], 65535)
			}
			bad()
			be.PutUint16(b[pos:], old)
		}
		data[3] = -int64(size)
		bad()
		data, b = sparseLeafFixture(size, 0x89, 8, 1)
		bad()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e = decodeV4Leaf(ctx, b, 1024, data); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
}

func TestV4SparseTables(t *testing.T) {
	m, pages := v4TestTables(512, 499)
	for _, i := range []int{1, 3, 246, 247, 248, 249, 495, 496, 497} {
		m.data[i] = 0
		pos := append([]int64{m.free}, m.moreFree...)[i/248]
		b := pages[pos]
		be.PutUint16(b[16+2*(i%248):], 65535)
		be.PutUint32(b[12:], u32(b, 12)-1)
	}
	read := func(at int64) ([]byte, error) { return pages[at], nil }
	first, proofs, e := m.readTables(t.Context(), 512, read)
	if e != nil || len(proofs) != 3 {
		t.Fatal(e)
	}
	if _, e = startV4Leaf(make([]byte, 512), 512, m.data, first, 0); e != nil {
		t.Fatal(e)
	}
	for _, p := range proofs {
		page := pages[p.Offset]
		page[15] ^= 1
		raw, a, e := m.readTables(t.Context(), 512, read)
		if !errors.Is(e, f.ErrCorrupt) || raw != nil || a != nil {
			t.Fatal("nused")
		}
		page[15] ^= 1
	}
	// Moving the marker to a different slot preserves the count.
	first[2], first[4] = first[4], first[2]
	first[3], first[5] = first[5], first[3]
	if _, e = startV4Leaf(make([]byte, 512), 512, m.data, first, 0); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("slot position")
	}
}

func FuzzV4Sparse(fz *testing.F) {
	fz.Add(byte(3), byte(3), uint16(9), byte(3), byte(255))
	fz.Add(byte(7), byte(15), uint16(32769), byte(14), byte(255))
	fz.Add(byte(0), byte(12), uint16(65535), byte(5), byte(7))
	fz.Fuzz(func(t *testing.T, s, c byte, mask uint16, addr, flip byte) {
		size := 512 << (s % 8)
		n := 1 + int(c%16)
		target := int(addr) % (n + 2)
		data, b := sparseLeafFixture(size, mask, n, target)
		good := mask&1 != 0 && mask&(1<<(n-1)) != 0 && target < n && mask&(1<<target) != 0
		if int(flip) < n {
			off := size - 4 - 2*(n-int(flip))
			if data[flip] == 0 {
				be.PutUint16(b[off:], 0)
			} else {
				be.PutUint16(b[off:], 65535)
			}
			good = false
		}
		out, e := decodeV4Leaf(t.Context(), b, 1024, data)
		if good != (e == nil) {
			t.Fatal(n, mask, target, flip, e)
		}
		if !good {
			return
		}
		pages := 0
		for i := range n {
			if mask&(1<<i) != 0 {
				pages++
			}
		}
		if out.ref.Pages != pages || out.owners[target][48] != 12 || out.ref.LogicalPages != 0 && out.ref.LogicalPages != n ||
			(out.ref.LogicalPages == 0) != (pages == n) {
			t.Fatal("accounting")
		}
	})
}
