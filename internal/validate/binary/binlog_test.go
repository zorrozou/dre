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

func binlogSeed() []byte {
	b := []byte(bin.BinlogMagic)
	add := func(kind byte, n int) []byte {
		e := make([]byte, n)
		e[4] = kind
		binary.LittleEndian.PutUint32(e[5:], 3)
		binary.LittleEndian.PutUint32(e[9:], uint32(n))
		binary.LittleEndian.PutUint32(e[13:], uint32(len(b)+n))
		return e
	}
	save := func(e []byte) {
		binary.LittleEndian.PutUint32(e[len(e)-4:], crc32.ChecksumIEEE(e[:len(e)-4]))
		b = append(b, e...)
	}
	e := add(15, 123)
	e[19] = 4
	copy(e[21:], "8.4.0")
	e[75], e[77], e[79], e[90], e[118] = 19, 13, 8, 99, 1
	save(e)
	save(add(16, 31))
	save(add(3, 23))
	return b
}

func TestBinlogBounds(t *testing.T) {
	raw := binlogSeed()
	off := int64(7)
	p := append(make([]byte, off), raw...)
	p = append(p, raw...)
	origin := bytes.Clone(p)
	for n := 1; n <= len(raw)+1; n++ {
		m, e := bin.Binlog(t.Context(), archiveView(t, p, 1<<20), off, nil, c.Request{MaxRecord: int64(n)})
		if e != nil || len(m) > 1 {
			t.Fatal(n, m, e)
		}
		if n < 9 {
			if len(m) > 0 {
				t.Fatal(n, m)
			}
			continue
		}
		if len(m) != 1 || m[0].End > off+int64(n) {
			t.Fatal(n, m)
		}
		switch {
		case n >= len(raw):
			if m[0].Result != "passed" || m[0].End != off+int64(len(raw)) {
				t.Fatal(n, m)
			}
		case n >= len(raw)-23:
			if m[0].Result != "prefix" || m[0].End != off+int64(len(raw)-23) {
				t.Fatal(n, m)
			}
		default:
			if m[0].Result != "unbounded" {
				t.Fatal(n, m)
			}
		}
	}
	if !bytes.Equal(origin, p) {
		t.Fatal("source changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	q := c.Request{MaxRecord: 4096}
	if _, e := bin.Binlog(ctx, archiveView(t, p, 1<<16), off, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, budget := range []int64{1, 10, 30, 156, 175, 190, 200, 229} {
		if _, e := bin.Binlog(t.Context(), archiveView(t, p, budget), off, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(budget, e)
		}
	}
}

func FuzzBinlog(f *testing.F) {
	base := binlogSeed()
	f.Add(base, uint16(0), uint16(4096))
	f.Add([]byte(bin.BinlogMagic), uint16(4), uint16(181))
	f.Add([]byte{255, 255, 255, 255}, uint16(136), uint16(4096))
	f.Fuzz(func(t *testing.T, b []byte, offset, limit uint16) {
		if len(b) == 0 || len(b) > 65536 {
			return
		}
		a := bytes.Clone(base)
		copy(a[int(offset)%len(a):], b)
		fixed := bytes.Clone(a)
		for _, pair := range [][2]int{{4, 127}, {127, 158}, {158, 181}} {
			part := fixed[pair[0] : pair[1]-4]
			binary.LittleEndian.PutUint32(fixed[pair[1]-4:], crc32.ChecksumIEEE(part))
		}
		for _, raw := range [][]byte{b, a, fixed} {
			n := int64(limit) + 1
			m, e := bin.Binlog(t.Context(), archiveView(t, raw, 1<<23), 0, nil, c.Request{MaxRecord: n})
			if e != nil || len(m) > 1 || len(m) == 1 && (m[0].End < 9 || m[0].End > min(n, int64(len(raw)))) {
				t.Fatal(len(raw), n, m, e)
			}
		}
	})
}
