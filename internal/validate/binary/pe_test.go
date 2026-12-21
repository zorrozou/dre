package binary_test

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func testPE(wide bool) []byte {
	b := make([]byte, 1024)
	copy(b, "MZ")
	copy(b[128:], "PE\x00\x00")
	off := 152
	optional, arch, kind := 224, 0x14c, 0x10b
	if wide {
		optional, arch, kind = 240, 0x8664, 0x20b
	}
	le := binary.LittleEndian
	for i, v := range map[int]int{132: arch, 134: 1, 148: optional, 150: 0x2002, off: kind} {
		le.PutUint16(b[i:], uint16(v))
	}
	section := off + optional
	copy(b[section:], ".data")
	for i, v := range map[int]int{
		60: 128, off + 32: 4096, off + 36: 512, off + 56: 8192, off + 60: 512, section - 132: 16,
		section + 8: 100, section + 12: 4096, section + 16: 512, section + 20: 512, section + 36: 0x40000040,
	} {
		le.PutUint32(b[i:], uint32(v))
	}
	return b
}
func TestPE(t *testing.T) {
	for _, wide := range []bool{false, true} {
		b := testPE(wide)
		f, e := pe.NewFile(bytes.NewReader(b))
		if e != nil || len(f.Sections) != 1 || f.Sections[0].Size != 512 || f.Sections[0].Offset != 512 {
			t.Fatal(e)
		}
		data := append(bytes.Clone(b), b...)
		v := testView(data, 0, 0)
		for i := int64(1); i <= 1024; i++ {
			x, e := bin.PE(t.Context(), v, 0, nil, c.Request{MaxRecord: i})
			if e != nil || len(x) > 1 || len(x) == 1 && (x[0].End > i || i < 1024 && x[0].Result == "structured") {
				t.Fatal(i, e, x)
			}
			if i == 1024 && (len(x) != 1 || x[0].End != 1024 || x[0].Result != "structured") {
				t.Fatal(x)
			}
		}
		if _, e := bin.PE(t.Context(), testView(data, 0, 160), 0, nil, c.Request{MaxRecord: 1024}); !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
	}
}
func FuzzPE(f *testing.F) {
	f.Add(testPE(true))
	f.Add(testPE(false))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 || len(b) > 1<<17 {
			return
		}
		x, e := bin.PE(t.Context(), testView(b, 0, 1<<20), 0, nil, c.Request{MaxRecord: 1 << 17})
		if e != nil && !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		if len(x) > 1 || len(x) == 1 && (x[0].End < 64 || x[0].End > int64(len(b))) {
			t.Fatal(x)
		}
	})
}
