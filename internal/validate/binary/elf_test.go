package binary_test

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

// Memory-only bytes reach well past the end of this actual file.
func segments(big bool) []byte {
	var order binary.ByteOrder = binary.LittleEndian
	if big {
		order = binary.BigEndian
	}
	b := make([]byte, 324)
	copy(b, "\x7fELF\x02\x01\x01")
	if big {
		b[5] = 2
	}
	for p, n := range map[int]uint16{16: 2, 18: 62, 52: 64, 54: 56, 56: 1} {
		order.PutUint16(b[p:], n)
	}
	order.PutUint32(b[20:], 1)
	order.PutUint32(b[64:], 1)
	for p, n := range map[int]uint64{32: 64, 80: 0xffffffffff800000, 96: 324, 104: 1 << 30, 112: 4096} {
		order.PutUint64(b[p:], n)
	}
	return b
}
func TestProgramHeaders(t *testing.T) {
	q := c.Request{MaxRecord: 4096}
	for _, big := range []bool{false, true} {
		b := segments(big)
		file, e := elf.NewFile(bytes.NewReader(b))
		if e != nil || len(file.Progs) != 1 || file.Progs[0].Filesz != 324 || file.Progs[0].Memsz != 1<<30 {
			t.Fatal(e)
		}
		data := append(bytes.Clone(b), b...)
		m, e := bin.ELF(t.Context(), testView(data, 0, 0), 0, nil, q)
		if e != nil || len(m) != 1 || m[0].End != 324 || m[0].Result != "structured" {
			t.Fatal(e, m)
		}
		for _, n := range []int64{1, 16, 70, 96} {
			if _, e := bin.ELF(t.Context(), testView(data, 0, n), 0, nil, q); !errors.Is(e, c.ErrBudget) {
				t.Fatal(n, e)
			}
		}
		for n := int64(1); n < 324; n++ {
			m, e := bin.ELF(t.Context(), testView(data, 0, 0), 0, nil, c.Request{MaxRecord: n})
			if e != nil || len(m) > 1 || len(m) != 0 && m[0].Result == "structured" {
				t.Fatal(n, m, e)
			}
		}
	}
	for _, ch := range []struct {
		at int
		n  uint64
	}{
		{32, 46}, {32, 1 << 63}, {72, 3}, {80, 123}, {96, 1 << 62}, {104, 323}, {112, 48}, {112, 1 << 63},
	} {
		b := segments(false)
		binary.LittleEndian.PutUint64(b[ch.at:], ch.n)
		x, e := bin.ELF(t.Context(), testView(b, 0, 0), 0, nil, q)
		if e != nil || len(x) != 1 || x[0].Result != "unbounded" {
			t.Fatal(ch, x, e)
		}
	}
}
func FuzzELF(f *testing.F) {
	f.Add(segments(false))
	f.Add(segments(true))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 || len(b) > 1<<17 {
			return
		}
		x, e := bin.ELF(t.Context(), testView(b, 0, 1<<20), 0, nil, c.Request{MaxRecord: 1 << 17})
		if e != nil && !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		if len(x) > 1 || len(x) == 1 && (x[0].End < 16 || x[0].End > int64(len(b))) {
			t.Fatal(x)
		}
	})
}
