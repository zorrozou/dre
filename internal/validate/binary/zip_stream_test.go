package binary

import (
	"bytes"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"testing"
)

func TestZIPDescriptorMarker(t *testing.T) {
	const marker = 0x08074b50
	for _, width := range []int{12, 20} {
		for _, signed := range []bool{false, true} {
			for _, ambiguous := range []bool{false, true} {
				z := zipFile{crc: marker, packed: 5, plain: 9}
				if ambiguous {
					z.packed = marker
					if width == 20 {
						z.packed |= uint64(marker) << 32
					}
					z.plain = z.packed
				}
				var b []byte
				if signed {
					b = le.AppendUint32(b, marker)
				}
				b = le.AppendUint32(b, marker)
				if width == 12 {
					b = le.AppendUint32(le.AppendUint32(b, uint32(z.packed)), uint32(z.plain))
				} else {
					b = le.AppendUint64(le.AppendUint64(b, z.packed), z.plain)
				}
				w := c.Span{Length: int64(len(b))}
				v, e := content.NewSource(bytes.NewReader(b), "disk", c.ViewDescriptor{ID: "disk", Read: w}, nil, 17, 0)
				if e != nil {
					t.Fatal(e)
				}
				st, e := content.NewStream(t.Context(), v, w)
				if e != nil {
					t.Fatal(e)
				}
				ok, e := z.streamDescriptor(st, width)
				if e != nil || ok == ambiguous || ok && st.Position() != w.End() {
					t.Fatal(width, signed, ok, e, st.Position())
				}
			}
		}
	}
}
