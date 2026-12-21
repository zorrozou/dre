package content

import (
	"bytes"
	"context"
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"testing"
)

func TestRTIME(t *testing.T) {
	// 'a' last occurred before 'b'. The final reference crosses its own start.
	in := []byte{'a', 0, 'b', 0, 'c', 0, 'a', 8}
	if b, e := decodeRTime(t.Context(), in, 12); e != nil || string(b) != "abcabcabcabc" {
		t.Fatal(b, e)
	}
	for _, n := range []int64{-1, 0, 10, 13, 65537} {
		if b, e := decodeRTime(t.Context(), in, n); b != nil || !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(b, e)
		}
	}
	out, e := decodeRTime(t.Context(), bytes.Repeat([]byte{'x', 255}, 256), 65536)
	if e != nil || !bytes.Equal(out, bytes.Repeat([]byte("x"), 65536)) {
		t.Fatal(len(out), e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := decodeRTime(ctx, in, 12); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func FuzzRTime(fz *testing.F) {
	fz.Add([]byte("x\x03a\x01x\x0bx\x03"))
	fz.Add([]byte{'a', 0, 'b', 0, 'c', 0, 'a', 8})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 128 {
			return
		}
		// An independently materialized repeating substring gives the copy.
		var want []byte
		first := [256]int{}
		for i := 0; i+1 < len(b); i += 2 {
			val, n := b[i], int(b[i+1])
			want = append(want, val)
			part := bytes.Clone(want[first[val]:])
			first[val] = len(want)
			for n > 0 {
				k := min(n, len(part))
				want = append(want, part[:k]...)
				n -= k
			}
		}
		actual, e := decodeRTime(t.Context(), b, int64(len(want)))
		if len(b)%2 != 0 || len(b) == 0 {
			if e == nil {
				t.Fatal("accepted partial pair")
			}
			return
		}
		if e != nil || !bytes.Equal(want, actual) {
			t.Fatal(b, e)
		}
	})
}
