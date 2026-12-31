package xfs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func modelV4Leaf(size int, locations []uint32, dead int) []byte {
	a := make([]byte, size)
	be.PutUint16(a[8:], 0xd2f1)
	be.PutUint16(a[12:], uint16(len(locations)))
	be.PutUint16(a[14:], uint16(dead))
	for i, x := range locations {
		be.PutUint32(a[16+i*8:], uint32(10+i))
		be.PutUint32(a[20+i*8:], x)
	}
	be.PutUint16(a[size-8:], 16)
	be.PutUint16(a[size-6:], 24)
	be.PutUint32(a[size-4:], 2)
	return a
}
func TestV4LeafIndex(t *testing.T) {
	n := 0
	for _, size := range []int{512, 1024, 4096, 8192, 65536} {
		b := modelV4Leaf(size, []uint32{2, 4, 0, uint32(size/8 + 2), 0}, 2)
		// Equal hashes are allowed, but are ambiguous for a deleted name.
		be.PutUint32(b[24:], 12)
		out, err := decodeV4Leaf(t.Context(), b, 1024, []int64{4096, 8192})
		if err != nil || out.ref.Stale != 2 || out.ref.Entries != 5 || out.keys.leaves[12] != 2 || !out.keys.stale[12] || out.owners[1][16] != 13 || len(out.owners[0]) != 2 || out.best[1] != 24 {
			t.Fatal(size, out, err)
		}
		for _, i := range []int{0, 7, 8, 10, 12, 14, 16, 20, 28, 32, 40, size - 7, size - 5, size - 1} {
			b[i] ^= 0xff
			if _, err = decodeV4Leaf(t.Context(), b, 1024, []int64{4096, 8192}); err == nil {
				t.Fatal(size, i)
			}
			b[i] ^= 0xff
			n++
		}
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err = decodeV4Leaf(canceled, b, 1024, []int64{4096, 8192}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, err = decodeV4Leaf(t.Context(), b, 1<<63-1, []int64{4096, 8192}); !errors.Is(err, f.ErrRange) {
			t.Fatal(err)
		}
	}
	fmt.Println("V4 leaf model", 5, n)
}

// Oracle works in eight-byte directory addresses. Crossing into another
// page is allowed. A target in a reserved header or short tail is not.
func FuzzV4LeafIndex(fz *testing.F) {
	fz.Add(byte(0), uint32(6), uint32(66), byte(0))
	fz.Add(byte(3), uint32(0), uint32(0), byte(2))
	fz.Fuzz(func(t *testing.T, p byte, a, b uint32, stale byte) {
		size := 512 << int(p%8)
		cap := uint32(size / 8)
		if p&8 != 0 {
			a %= cap * 3
			b %= cap * 3
		}
		x := modelV4Leaf(size, []uint32{2, 4, a, b}, int(stale))
		n := 0
		seen := map[uint32]bool{2: true, 4: true}
		good := true
		for _, z := range []uint32{a, b} {
			if z == 0 {
				n++
				continue
			}
			if seen[z] || z >= cap*2 || z%cap < 2 || z%cap == cap-1 {
				good = false
			}
			seen[z] = true
		}
		out, err := decodeV4Leaf(t.Context(), x, 6144, []int64{4096, 8192})
		if (err == nil) != (good && int(stale) == n) {
			t.Fatal(size, a, b, stale, err)
		}
		if err == nil && len(out.owners[0])+len(out.owners[1]) != 4-n {
			t.Fatal(out)
		}
	})
}
