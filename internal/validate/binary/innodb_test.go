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

func innoFix(p []byte) {
	lut := crc32.MakeTable(crc32.Castagnoli)
	v := crc32.Checksum(p[4:26], lut) ^ crc32.Checksum(p[38:len(p)-8], lut)
	binary.BigEndian.PutUint32(p, v)
	copy(p[len(p)-8:], p[:4])
	copy(p[len(p)-4:], p[20:24])
}

func innoSeed() []byte {
	be := binary.BigEndian
	p := make([]byte, 5*4096)
	for i, kind := range []uint16{8, 5, 3, 17855} {
		b := p[i*4096 : (i+1)*4096]
		be.PutUint32(b[4:], uint32(i))
		be.PutUint32(b[20:], 320+uint32(i))
		be.PutUint16(b[24:], kind)
		be.PutUint32(b[34:], 7)
		if i == 0 {
			be.PutUint32(b[38:], 7)
			be.PutUint32(b[46:], 5)
			be.PutUint32(b[50:], 256)
			be.PutUint32(b[54:], 225)
			be.PutUint32(b[170:], 2)
			b[174] = 0xaa
			for j := 175; j < 238; j++ {
				b[j] = 255
			}
		}
		innoFix(b)
	}
	return p
}

func TestInnoBounds(t *testing.T) {
	const off = 127
	p := innoSeed()
	b := append(make([]byte, off), p...)
	b = append(b, p...)
	saved := bytes.Clone(b)
	for _, n := range []int64{1, 35, 57, 58, 127, 4096, 8192, 12287, 12288, 16384, 20479, 20480, 35816} {
		m, e := bin.InnoDB(t.Context(), archiveView(t, b, 1<<18), off, nil, c.Request{MaxRecord: n})
		if e != nil || len(m) > 1 {
			t.Fatal(n, m, e)
		}
		if n < 58 {
			if len(m) > 0 {
				t.Fatal(n, m)
			}
			continue
		}
		if len(m) != 1 || m[0].End > off+n {
			t.Fatal(n, m)
		}
		end, result := int64(58), "unbounded"
		if n >= 20480 {
			end, result = 20480, "passed"
		} else if n >= 12288 {
			end, result = n/4096*4096, "prefix"
		}
		if m[0].Result != result || m[0].End != off+end {
			t.Fatal(n, m)
		}
	}
	if !bytes.Equal(saved, b) {
		t.Fatal("input modified")
	}
	q := c.Request{MaxRecord: 1 << 18}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := bin.InnoDB(ctx, archiveView(t, b, 1<<16), off, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, n := range []int64{1, 57, 58, 4096, 12288, 20479} {
		if _, e := bin.InnoDB(t.Context(), archiveView(t, b, n), off, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(n, e)
		}
	}
}

func FuzzInnoDB(f *testing.F) {
	seed := innoSeed()
	f.Add([]byte{255, 255, 255, 255}, uint16(46), uint16(30000), true)
	f.Add([]byte{255}, uint16(174), uint16(32000), true)
	f.Add([]byte{1}, uint16(12560), uint16(12767), false)
	f.Fuzz(func(t *testing.T, b []byte, off, limit uint16, fix bool) {
		if len(b) == 0 || len(b) > 4096 {
			return
		}
		p := bytes.Clone(seed)
		at := int(off) % len(p)
		copy(p[at:], b)
		if fix {
			start := at &^ 4095
			innoFix(p[start : start+4096])
		}
		n := int64(limit) + 1
		m, e := bin.InnoDB(t.Context(), archiveView(t, p, 1<<18), 0, nil, c.Request{MaxRecord: n})
		if e != nil || len(m) > 1 || len(m) == 1 && (m[0].End < 58 || m[0].End > min(n, int64(len(p))) || m[0].Bounded() && m[0].End%4096 != 0) {
			t.Fatal(n, m, e)
		}
	})
}
