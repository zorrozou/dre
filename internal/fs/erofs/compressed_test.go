package erofs

import (
	"slices"
	"testing"
)

func TestFullOffsets(t *testing.T) {
	entries := []zentry{{kind: lzHead, block: 1}, {kind: lzHead, block: 2, offset: 197}, {kind: continuation, back: 1, forward: 1, offset: 197}, {kind: plainHead, offset: 27}}
	if heads, e := validateHeads(entries, 3*4096+27, 4096, 2, false, false); e != nil || !slices.Equal(heads, []int{0, 1}) {
		t.Fatal(heads, e)
	}
	for _, change := range []func([]zentry){
		func(x []zentry) { x[0].kind = continuation },
		func(x []zentry) { x[0].offset = 3 },
		func(x []zentry) { x[1].offset = 4096 },
		func(x []zentry) { x[1].block = 8 },
		func(x []zentry) { x[2].offset = 13 },
		func(x []zentry) { x[2].back = 3 },
		func(x []zentry) { x[2].forward = 2 },
		func(x []zentry) { x[3].block = 4 },
		func(x []zentry) { x[3].offset = 29 },
		func(x []zentry) { x[3].kind = 3 },
	} {
		x := slices.Clone(entries)
		change(x)
		if _, e := validateHeads(x, 3*4096+27, 4096, 2, false, false); e == nil {
			t.Fatal(x)
		}
	}
}
func FuzzIndexes(fz *testing.F) {
	fz.Add([]byte("reference"), uint16(0xf110), uint8(16))
	fz.Fuzz(func(t *testing.T, raw []byte, mask uint16, code uint8) {
		if len(raw) > 4096 {
			return
		}
		tmp := make([]zentry, int(code%17))
		if unpackGroup(raw, tmp, false) == nil {
			_, _ = validateHeads(tmp, int64(len(tmp))*4096, 4096, uint32(len(tmp)), true, false)
		}
		if readFull(raw, tmp, false) == nil {
			_, _ = validateHeads(tmp, int64(len(tmp))*4096, 4096, uint32(len(tmp)), false, false)
		}
		// Independently encode one 16-entry pack, without byte-aligned fields.
		var want []int
		packed := make([]byte, 32)
		full := make([]byte, 8*16)
		mask |= 1
		for i := 0; i < 16; i++ {
			var bits uint16
			b := full[i*8:]
			if mask>>i&1 != 0 {
				want = append(want, i)
				bits = 1 << 12
				le.PutUint16(b, 1)
				le.PutUint32(b[4:], uint32(len(want)))
			} else {
				next := i + 1
				for next < 16 && mask>>next&1 == 0 {
					next++
				}
				back := i - want[len(want)-1]
				bits = 2<<12 | uint16(back)
				if i == 15 {
					bits = 2<<12 | 1
				}
				le.PutUint16(b, 2)
				le.PutUint16(b[4:], uint16(back))
				le.PutUint16(b[6:], uint16(next-i))
			}
			for j := 0; j < 14; j++ {
				pos := i*14 + j
				packed[pos/8] |= byte((bits>>j)&1) << (pos % 8)
			}
		}
		for _, compact := range []bool{false, true} {
			index := make([]zentry, 16)
			var e error
			if compact {
				e = unpackGroup(packed, index, false)
			} else {
				e = readFull(full, index, false)
			}
			if e != nil {
				t.Fatal(e)
			}
			got, e := validateHeads(index, 65536, 4096, uint32(len(want)), compact, false)
			if e != nil || !slices.Equal(got, want) {
				t.Fatal(e, mask, got, want)
			}
		}
	})
}
