package binary_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func walSeed() []byte {
	p := make([]byte, 8192)
	le := binary.LittleEndian
	le.PutUint16(p, 0xd118)
	le.PutUint16(p[2:], 6)
	le.PutUint32(p[4:], 1)
	le.PutUint64(p[8:], 5<<20)
	le.PutUint64(p[24:], 213501)
	le.PutUint32(p[32:], 1<<20)
	le.PutUint32(p[36:], 8192)
	table := crc32.MakeTable(crc32.Castagnoli)
	for i := 40; i < 88; i += 24 {
		r := p[i : i+24]
		le.PutUint32(r, 24)
		prev := uint64(5<<20) - 64
		if i == 40 {
			r[16] = 0x20
		} else {
			r[16] = 0x40
			prev = (5 << 20) + 40
		}
		le.PutUint64(r[8:], prev)
		le.PutUint32(r[20:], crc32.Checksum(r[:20], table))
	}
	return p
}

func TestWALBounds(t *testing.T) {
	const off = 101
	p := append(make([]byte, off), walSeed()...)
	p = append(p, make([]byte, 1<<20-8192)...)
	p = append(p, walSeed()...)
	saved := bytes.Clone(p)
	for _, n := range []int64{1, 16, 32, 39, 40, 41, 63, 64, 75, 87, 88, 8192, 1<<20 - 1, 1 << 20, 1<<20 + 8192} {
		m, e := bin.PGWAL(t.Context(), archiveView(t, p, 2<<20), off, nil, c.Request{MaxRecord: n})
		if e != nil || len(m) > 1 {
			t.Fatal(n, m, e)
		}
		if n < 40 {
			if len(m) > 0 {
				t.Fatal(n, m)
			}
			continue
		}
		if len(m) != 1 || m[0].End > off+n {
			t.Fatal(n, m)
		}
		var end int64 = 40
		result := "unbounded"
		switch {
		case n >= 1<<20:
			end, result = 1<<20, "passed"
		case n >= 88:
			end, result = 88, "prefix"
		case n >= 64:
			end, result = 64, "prefix"
		}
		if m[0].End != off+end || m[0].Result != result {
			t.Fatal(n, m)
		}
	}
	if !bytes.Equal(saved, p) {
		t.Fatal("input changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	q := c.Request{MaxRecord: 1 << 20}
	if _, e := bin.PGWAL(ctx, archiveView(t, p, 2<<20), off, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, n := range []int64{1, 39, 40, 8192, 8192 + 40, 1<<20 - 1} {
		if _, e := bin.PGWAL(t.Context(), archiveView(t, p, n), off, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(n, e)
		}
	}
}

func FuzzPGWAL(f *testing.F) {
	seed := walSeed()
	f.Add([]byte{255, 255, 255, 255}, uint16(40), uint16(8192))
	f.Add([]byte{1, 2}, uint16(20), uint16(8147))
	f.Add([]byte{0, 4, 7, 0}, uint16(0), uint16(72))
	f.Fuzz(func(t *testing.T, b []byte, where, limit uint16) {
		if len(b) == 0 || len(b) > 8192 {
			return
		}
		raw := bytes.Clone(seed)
		copy(raw[int(where)%len(raw):], b)
		n := int64(limit) + 1
		m, e := bin.PGWAL(t.Context(), archiveView(t, raw, 1<<17), 0, nil, c.Request{MaxRecord: n})
		if e != nil || len(m) > 1 || len(m) == 1 && (m[0].End > min(8192, n) || m[0].End < 40 || m[0].Bounded()) {
			t.Fatal(n, m, e)
		}
	})
}
