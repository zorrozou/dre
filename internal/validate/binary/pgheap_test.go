package binary_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func heapSeed() []byte {
	p := make([]byte, 8192)
	le := binary.LittleEndian
	le.PutUint16(p[12:], 28)
	le.PutUint16(p[14:], 8160)
	copy(p[16:], bin.PGHeapMagic)
	le.PutUint32(p[24:], 8160|1<<15|28<<17)
	t := p[8160:]
	le.PutUint32(t, 112)
	le.PutUint16(t[16:], 1)
	le.PutUint16(t[18:], 1)
	le.PutUint16(t[20:], 0x900)
	t[22], t[24] = 24, 3
	return p
}

func TestPGHeapBounds(t *testing.T) {
	p := heapSeed()
	const off = 256
	b := append(make([]byte, off), p...)
	b = append(b, p...)
	saved := bytes.Clone(b)
	for _, n := range []int64{1, 16, 20, 23, 24, 28, 100, 8181, 8191, 8192, 8193, 16384} {
		m, e := bin.PGHeap(t.Context(), archiveView(t, b, 1<<17), off, nil, c.Request{MaxRecord: n})
		if e != nil || len(m) > 1 {
			t.Fatal(n, m, e)
		}
		if n < 24 {
			if len(m) > 0 {
				t.Fatal(n, m)
			}
			continue
		}
		if len(m) != 1 || m[0].End > off+n {
			t.Fatal(n, m)
		}
		if n >= 8192 {
			if m[0].Result != "structured" || m[0].End != off+8192 {
				t.Fatal(n, m)
			}
		} else if m[0].Bounded() {
			t.Fatal(n, m)
		}
	}
	if !bytes.Equal(saved, b) {
		t.Fatal("input changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	q := c.Request{MaxRecord: 8192}
	if _, e := bin.PGHeap(ctx, archiveView(t, b, 1<<17), off, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, n := range []int64{1, 23, 24, 8160, 8191} {
		if _, e := bin.PGHeap(t.Context(), archiveView(t, b, n), off, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(n, e)
		}
	}
}

func FuzzPGHeap(f *testing.F) {
	base := heapSeed()
	f.Add([]byte{255, 255, 255, 255}, uint16(24), uint16(8192))
	f.Add([]byte{1, 0, 1}, uint16(12), uint16(8191))
	f.Add([]byte{173, 1}, uint16(8181), uint16(8124))
	f.Fuzz(func(t *testing.T, part []byte, where, limit uint16) {
		if len(part) == 0 || len(part) > 16384 {
			return
		}
		b := bytes.Clone(base)
		copy(b[int(where)%len(b):], part)
		for _, n := range []int64{8192, int64(limit) + 1} {
			m, e := bin.PGHeap(t.Context(), archiveView(t, b, 1<<17), 0, nil, c.Request{MaxRecord: n})
			if e != nil || len(m) > 1 {
				t.Fatal(n, m, e)
			}
			if len(m) == 1 && (m[0].End < 24 || m[0].End > min(n, 8192) || m[0].Bounded() && m[0].End != 8192) {
				t.Fatal(n, m)
			}
		}
	})
}
