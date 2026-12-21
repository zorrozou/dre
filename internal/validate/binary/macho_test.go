package binary_test

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func machBlob(big bool) []byte {
	b := make([]byte, 222)
	var order binary.ByteOrder = binary.LittleEndian
	cpu, sub := uint32(macho.CpuAmd64), uint32(3)
	if big {
		order = binary.BigEndian
		cpu = 0x1000012
		sub = 0
	}
	for off, x := range map[int]uint32{0: macho.Magic64, 4: cpu, 8: sub, 12: 2, 16: 1, 20: 72, 32: 25, 36: 72, 88: 7, 92: 3} {
		order.PutUint32(b[off:], x)
	}
	order.PutUint64(b[56:], 4096)
	order.PutUint64(b[64:], 8192)
	order.PutUint64(b[80:], 222)
	copy(b[40:], "__TEXT")
	return b
}
func machContainer() []byte {
	b := make([]byte, 1024+222)
	for off, x := range map[int]uint32{
		0: macho.MagicFat, 4: 2, 8: uint32(macho.CpuAmd64), 12: 3, 16: 512, 20: 222, 24: 9, 28: 0x1000012, 32: 0, 36: 1024, 40: 222, 44: 9,
	} {
		binary.BigEndian.PutUint32(b[off:], x)
	}
	copy(b[512:], machBlob(false))
	copy(b[1024:], machBlob(true))
	return b
}
func TestMachBounds(t *testing.T) {
	a := machContainer()
	ft, e := macho.NewFatFile(bytes.NewReader(a))
	if e != nil || len(ft.Arches) != 2 {
		t.Fatal(e)
	}
	for _, b := range [][]byte{machBlob(true), machBlob(false), a} {
		n := int64(len(b))
		v := testView(append(bytes.Clone(b), b...), 0, 0)
		for i := int64(1); i <= n; i++ {
			hits, e := bin.Mach(t.Context(), v, 0, nil, c.Request{MaxRecord: i})
			if e != nil || len(hits) > 1 || len(hits) == 1 && (hits[0].End > i || i < n && hits[0].Result == "structured") {
				t.Fatal(i, hits, e)
			}
			if i == n && (len(hits) != 1 || hits[0].Result != "structured" || hits[0].End != n) {
				t.Fatal(n, hits)
			}
		}
		for _, limit := range []int64{1, 8, 25, 37} {
			if _, e := bin.Mach(t.Context(), testView(b, 0, limit), 0, nil, c.Request{MaxRecord: n}); !errors.Is(e, c.ErrBudget) {
				t.Fatal(e)
			}
		}
	}
}
func FuzzMach(f *testing.F) {
	f.Add(machBlob(false))
	f.Add(machBlob(true))
	f.Add(machContainer())
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 || len(b) > 1<<17 {
			return
		}
		x, e := bin.Mach(t.Context(), testView(b, 0, 1<<20), 0, nil, c.Request{MaxRecord: 1 << 17})
		if e != nil && !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		if len(x) > 1 || len(x) == 1 && (x[0].End < 8 || x[0].End > int64(len(b))) {
			t.Fatal(x)
		}
	})
}
