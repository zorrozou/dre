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

func tinyEMF() []byte {
	b := make([]byte, 88+24+24+20)
	for at, n := range map[int]uint32{
		0: 1, 4: 88, 40: 0x464d4520, 44: 65536, 48: uint32(len(b)), 52: 4, 56: 1,
		72: 640, 76: 480, 80: 160, 84: 120,
		88: 42, 92: 24, 112: 43, 116: 24, 136: 14, 140: 20, 148: 16, 152: 20,
	} {
		binary.LittleEndian.PutUint32(b[at:], n)
	}
	return b
}

func TestEMFLimits(t *testing.T) {
	unit := tinyEMF()
	if !bin.EMFHeader(unit[40:88]) || bin.EMFHeader(unit[:88]) || bin.EMFHeader(unit[40:87]) {
		t.Fatal("signature offset")
	}
	data := bytes.Repeat(unit, 3)
	n := int64(len(unit))
	q := c.Request{MaxRecord: int64(len(data))}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := bin.EMF(ctx, testView(data, 0, 0), 0, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, at := range []int64{-1, n - 1, int64(len(data))} {
		if _, e := bin.EMF(t.Context(), testView(data, n, 0), at, nil, q); !errors.Is(e, c.ErrRange) {
			t.Fatal(e, at)
		}
	}
	for _, limit := range []int64{1, 40, 87, 88, 88 + n - 1} {
		if _, e := bin.EMF(t.Context(), testView(data, 0, limit), n, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(e, limit)
		}
	}
	for _, at := range []int64{0, n, n * 2} {
		m, e := bin.EMF(t.Context(), testView(data, at, 88+n), at, nil, q)
		if e != nil || len(m) != 1 || m[0].End != at+n || m[0].Anchor != 40 || m[0].Result != "structured" || m[0].Codec != "emf" {
			t.Fatal(e, m)
		}
	}
	for cut := int64(1); cut < n; cut++ {
		m, e := bin.EMF(t.Context(), testView(data, 0, 0), n, nil, c.Request{MaxRecord: cut})
		if e != nil || len(m) > 1 || len(m) == 1 && (m[0].Result != "unbounded" || m[0].End != n+88 || cut < 88) {
			t.Fatal(e, m, cut)
		}
	}
	for where, bad := range map[int]uint32{0: 9, 4: 104, 40: 0, 44: 1, 48: 159, 52: 5, 56: 65536,
		60: 0x40000000, 64: 108, 68: 1, 72: 0, 76: 0, 80: 0, 84: 0x80000000,
		88: 14, 92: 28, 112: 0x7fffffff, 116: 8, 136: 43, 140: 16, 144: 1, 148: 12, 152: 0} {
		x := bytes.Clone(unit)
		binary.LittleEndian.PutUint32(x[where:], bad)
		m, e := bin.EMF(t.Context(), testView(x, 0, 0), 0, nil, q)
		if e != nil || len(m) > 1 || len(m) == 1 && m[0].Result != "unbounded" {
			t.Fatal(e, m, where)
		}
	}
}

func FuzzEMF(f *testing.F) {
	b := tinyEMF()
	f.Add(uint16(0), []byte{1, 0, 0, 0})
	f.Add(uint16(4), []byte{108})
	f.Add(uint16(88), []byte{81, 0, 0, 0})
	f.Add(uint16(112), []byte{84, 0, 0, 0})
	f.Add(uint16(140), []byte{0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, at uint16, patch []byte) {
		data := bytes.Clone(b)
		copy(data[int(at)%len(data):], patch)
		limit := int64(len(data))
		m, e := bin.EMF(t.Context(), testView(data, 0, 0), 0, nil, c.Request{MaxRecord: limit})
		if e != nil || len(m) > 1 {
			t.Fatal(e, m)
		}
		if len(m) > 0 {
			hit := m[0]
			if hit.Anchor != 40 || hit.End > limit || hit.End < 88 || hit.End%4 != 0 ||
				hit.Result != "structured" && hit.Result != "unbounded" || hit.Result == "unbounded" && hit.End != 88 {
				t.Fatal(hit)
			}
		}
	})
}
