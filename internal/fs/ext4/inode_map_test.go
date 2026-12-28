package ext4

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestExtentCountWords(t *testing.T) {
	for raw := 0; raw < 65536; raw++ {
		n, unwritten := f.DecodeExtentLength(uint16(raw))
		encode := int(n)
		if unwritten {
			encode += 32768
		}
		if encode != raw || unwritten != (raw > 32768) || n > 32768 {
			t.Fatalf("length %d decoded as %d/%t", raw, n, unwritten)
		}
	}
}

func FuzzBoundedRoot(fz *testing.F) {
	fz.Add(uint16(2), uint16(0), []byte("root"))
	fz.Add(uint16(1), uint16(1), make([]byte, 48))
	fz.Fuzz(func(t *testing.T, n, depth uint16, data []byte) {
		var b [128]byte
		le.PutUint16(b[40:], 0xf30a)
		le.PutUint16(b[42:], n%6)
		le.PutUint16(b[44:], 4)
		le.PutUint16(b[46:], depth%7)
		copy(b[52:100], data)
		d := disk{}
		d.blocks = 32768
		d.extentMaps = true
		before := b
		m := d.inspectRoot(b[:], extentFlag)
		if b != before {
			t.Fatal("modified record")
		}
		if n%6 > 4 || depth%7 > 5 {
			if m.State != "invalid_header" || len(m.Slots) != 0 || m.Header != nil {
				t.Fatal("invalid header accepted")
			}
			return
		}
		if len(m.Slots) != 4 || m.Header == nil {
			t.Fatal("incomplete root")
		}
		for i, s := range m.Slots {
			declared := i < int(m.Header.Entries)
			if declared != (s.State == "declared" || s.State == "invalid") {
				t.Fatal("inactive slot promoted")
			}
			if s.State == "declared" || s.State == "residual" {
				size := uint64(1)
				if s.Blocks != nil {
					size = uint64(*s.Blocks)
				}
				if size == 0 || s.Physical == 0 || s.Physical+size > uint64(d.blocks) || uint64(s.Logical)+size > 1<<32 {
					t.Fatal("reported run crosses an address boundary")
				}
			}
		}
	})
}
