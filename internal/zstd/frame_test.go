package zstd

import (
	"bytes"
	"context"
	"encoding/hex"
	"testing"
)

const sampleABC = "28b52ffd2478550000186162630100d2d40d01e599dbf8"
const sampleHuffman = "28b52ffd248c15020042c80d86222212108d143afaa68d0b967b3ba19620a87e0ff66abf5d90250d6a89e372001d61637617506214092413f7d73a41a994b21a852e0602008c8a8d62a0ccd382bf30"

func vector(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}
func TestFrame(t *testing.T) {
	check := func(p, want []byte) {
		t.Helper()
		framed := append(bytes.Clone(p), 0, 1)
		out, n, err := Decode(t.Context(), framed, len(want))
		if err != nil || n != len(p) || !bytes.Equal(out, want) {
			t.Fatal(err, n, len(p), len(out))
		}
		for end := 0; end < len(p); end++ {
			if got, n, err := Decode(t.Context(), p[:end], len(want)); got != nil || n != 0 || err == nil {
				t.Fatal("truncated", end)
			}
		}
	}
	check(vector(sampleABC), bytes.Repeat([]byte("abc"), 40))
	check(vector("28b52ffd0400550000186162630100d2d40d01e599dbf8"), bytes.Repeat([]byte("abc"), 40))
	check(vector("28b52ffda4010002005400001041410100fbff39c00209000041df81440e"), bytes.Repeat([]byte("A"), 131073))
	// Raw, RLE, and compressed block with only raw literals.
	check(vector("28b52ffd20091800006162631a0000442d00001878797a00"), []byte("abcDDDxyz"))
	// All content size widths and a zero dictionary ID.
	for _, head := range []string{"2001", "210001", "22000001", "230000000001", "a001000000", "e00100000000000000", "0000", "0068"} {
		check(vector("28b52ffd"+head+"0900007a"), []byte("z"))
	}
	check(vector("28b52ffd60000003080071"), bytes.Repeat([]byte("q"), 256))
}

func TestInvalid(t *testing.T) {
	bad := func(p []byte, limit int) {
		t.Helper()
		got, n, e := Decode(t.Context(), p, limit)
		if got != nil || n != 0 || e == nil {
			t.Fatalf("accepted %x", p[:min(len(p), 60)])
		}
	}
	for _, s := range []string{
		"502a4d1800000000", "28b52ffd2000010000", "28b52ffd280109000061",
		"28b52ffd21010109000061", "28b52ffd006909000061", "28b52ffd2001070000",
		"28b52ffde0ffffffffffffffff09000061", "28b52ffd200209000061",
		"28b52ffd2478550000186162630100d2d40d01e599dbf9",
	} {
		bad(vector(s), maxUnit)
	}
	for _, n := range []int{-1, 0, 119, maxUnit + 1} {
		bad(vector(sampleABC), n)
	}
	bad(make([]byte, maxUnit+1), 1)
	p := vector("28b52ffd2001")
	p = append(p, make([]byte, 3*maxBlocks)...)
	bad(append(p, 9, 0, 0, 'x'), 1)
	// No repeat tables, no Huffman history, missing marker, bad mode,
	// oversized codes, extra bytes, and a forbidden zero-distance match.
	for _, body := range [][]byte{
		{0x13, 0x40, 0, 1, 0}, {0, 1, 0xfc, 1}, {0, 1, 0, 0}, {0, 1, 3, 1},
		{0, 1, 0x40, 36, 1}, {0, 1, 0x10, 32, 1}, {0, 1, 4, 53, 1},
		{0, 0, 0}, {0, 1, 0x54, 0, 1, 0, 3},
	} {
		bad(wrap(body), 4096)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if b, n, e := Decode(ctx, vector(sampleABC), 120); b != nil || n != 0 || e != context.Canceled {
		t.Fatal(b, n, e)
	}
}

func TestHistory(t *testing.T) {
	d := decoder{recent: [3]int{1, 4, 8}}
	for _, tc := range []struct {
		raw, literals, offset int
		want                  [3]int
	}{
		{8, 1, 5, [3]int{5, 1, 4}}, {2, 0, 4, [3]int{4, 5, 1}}, {1, 0, 5, [3]int{5, 4, 1}},
		{1, 1, 5, [3]int{5, 4, 1}}, {3, 0, 4, [3]int{4, 5, 4}},
	} {
		if x := d.offset(tc.raw, tc.literals); x != tc.offset || d.recent != tc.want {
			t.Fatal(x, tc, d.recent)
		}
	}
}

func wrap(body []byte) []byte {
	code := len(body)<<3 | 5
	return append([]byte{0x28, 0xb5, 0x2f, 0xfd, 0, 16, byte(code), byte(code >> 8), byte(code >> 16)}, body...)
}

func FuzzFrame(f *testing.F) {
	for _, src := range []string{sampleABC, sampleHuffman, "28b52ffd20091800006162631a0000442d00001878797a00"} {
		p := vector(src)
		f.Add(p)
		f.Add(p[9 : len(p)-4])
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 8192 {
			return
		}
		for _, p := range [][]byte{src, wrap(src)} {
			out, n, e := Decode(t.Context(), p, 4096)
			if e != nil {
				if n != 0 || out != nil {
					t.Fatal("partial success")
				}
				continue
			}
			if len(out) < 1 || len(out) > 4096 || n < 9 || n > len(p) {
				t.Fatal(len(out), n)
			}
			again, used, err := Decode(t.Context(), p[:n], len(out))
			if err != nil || used != n || !bytes.Equal(out, again) {
				t.Fatal("unstable replay", err)
			}
			if b, m, err := Decode(t.Context(), p[:n-1], 4096); b != nil || m != 0 || err == nil {
				t.Fatal("shorter frame decoded")
			}
		}
	})
}
