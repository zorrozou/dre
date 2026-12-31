package xfs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func v4TestTables(size, n int) (v4DirectoryBlocks, map[int64][]byte) {
	m := v4DirectoryBlocks{data: make([]int64, n)}
	for i := range m.data {
		m.data[i] = int64((n + 2 + i) * size)
	}
	pages := map[int64][]byte{}
	width := (size - 16) / 2
	for j := 0; j < n; j += width {
		at := int64((n - j + 1) * size)
		if j == 0 {
			m.free = at
		} else {
			m.moreFree = append(m.moreFree, at)
		}
		p := make([]byte, size)
		pages[at] = p
		copy(p, "XD2F")
		count := min(width, n-j)
		be.PutUint32(p[4:], uint32(j))
		be.PutUint32(p[8:], uint32(count))
		be.PutUint32(p[12:], uint32(count))
		for k := 0; k < count; k++ {
			be.PutUint16(p[16+k*2:], uint16((j+k)%57*8))
		}
	}
	return m, pages
}

func TestV4FreeTables(t *testing.T) {
	for _, size := range []int{512, 1024, 2048, 4096, 8192, 16384, 65536} {
		width := (size - 16) / 2
		largest := min(4096, (16<<20)/size)
		if v4TableCount(int64(size), largest+1) != 0 {
			t.Fatal("page ceiling", size)
		}
		for _, n := range []int{1, width - 1, width, width + 1, 2 * width, largest} {
			if n > largest {
				continue
			}
			m, pages := v4TestTables(size, n)
			calls := 0
			read := func(at int64) ([]byte, error) { calls++; return pages[at], nil }
			data, proofs, e := m.readTables(t.Context(), int64(size), read)
			if e != nil || len(data) != n*2 || len(proofs) != len(pages) || calls != len(pages) {
				t.Fatal(size, n, calls, e)
			}
			for k := range n {
				if u16(data, 2*k) != uint16(k%57*8) {
					t.Fatal("order", size, n, k)
				}
			}
			for i, p := range proofs {
				pos := int64(n+1-i*width) * int64(size)
				if p.Offset != pos || p.Length != int64(size) || p.SHA256 != fmt.Sprintf("%x", sha256.Sum256(pages[pos])) {
					t.Fatal("proof", size, n, i)
				}
			}
		}
	}
	const size = 512
	m, pages := v4TestTables(size, 497)
	read := func(at int64) ([]byte, error) { return pages[at], nil }
	fail := func(x v4DirectoryBlocks, ctx context.Context, r func(int64) ([]byte, error), want error) {
		t.Helper()
		data, refs, err := x.readTables(ctx, size, r)
		if data != nil || refs != nil || !errors.Is(err, want) {
			t.Fatal("partial table evidence", err, want)
		}
	}
	for _, extra := range [][]int64{nil, {512}, {512, 0}, {m.free, 512}, {512, 512}, {512, 1024, 1536}} {
		x := m
		x.moreFree = extra
		fail(x, t.Context(), nil, f.ErrCorrupt)
		if x.tableShape(size) {
			t.Fatal("shape", extra)
		}
	}
	for _, at := range append([]int64{m.free}, m.moreFree...) {
		for _, k := range []int{0, 4, 8, 12} {
			pages[at][k] ^= 128
			fail(m, t.Context(), read, f.ErrCorrupt)
			pages[at][k] ^= 128
		}
		fail(m, t.Context(), func(p int64) ([]byte, error) {
			if p == at {
				return pages[p][:511], nil
			}
			return read(p)
		}, f.ErrCorrupt)
		fail(m, t.Context(), func(p int64) ([]byte, error) {
			if p == at {
				return nil, f.ErrGap
			}
			return read(p)
		}, f.ErrGap)
		ctx, cancel := context.WithCancel(t.Context())
		fail(m, ctx, func(p int64) ([]byte, error) {
			if p == at {
				cancel()
			}
			return read(p)
		}, context.Canceled)
		cancel()
	}
	fail(m, t.Context(), nil, f.ErrCorrupt)
}

func FuzzV4FreeTables(fz *testing.F) {
	fz.Add(uint16(496), byte(0), uint16(1), uint16(12), byte(1))
	fz.Add(uint16(2040), byte(3), uint16(1), uint16(17), byte(0))
	fz.Add(uint16(4095), byte(3), uint16(2), uint16(4095), byte(64))
	fz.Fuzz(func(t *testing.T, raw uint16, shift byte, index, where uint16, mask byte) {
		size := 512 << (shift % 8)
		n := 1 + int(raw)%min(4096, (16<<20)/size)
		m, pages := v4TestTables(size, n)
		pos := append([]int64{m.free}, m.moreFree...)[int(index)%len(pages)]
		k := int(where) % size
		pages[pos][k] ^= mask
		data, refs, e := m.readTables(t.Context(), int64(size), func(at int64) ([]byte, error) { return pages[at], nil })
		if k < 16 && mask != 0 {
			if !errors.Is(e, f.ErrCorrupt) || data != nil || refs != nil {
				t.Fatal("header")
			}
			return
		}
		if e != nil || len(data) != n*2 || len(refs) != len(pages) {
			t.Fatal("size", size, n, e)
		}
		if refs[int(index)%len(pages)].SHA256 != fmt.Sprintf("%x", sha256.Sum256(pages[pos])) {
			t.Fatal("digest")
		}
	})
}
