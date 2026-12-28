package lzma

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"testing"
)

func fromHex(s string) []byte {
	b, e := hex.DecodeString(s)
	if e != nil {
		panic(e)
	}
	return b
}

var withMarker = fromHex("5d00008000ffffffffffffffff00381c88cdf09e596f4039a06b041d5657551bffff372c0000")
var withoutMarker = fromHex("5d00008000130000000000000000381c88cdf09e596f4039a06b041d54c55000")
var compressed = fromHex("e004af00115d0020908476c9740b9d090e1ffd772fd7cc0000")

func TestAlone(t *testing.T) {
	ctx := t.Context()
	for _, body := range [][]byte{withMarker, withoutMarker} {
		src := bytes.NewReader(append(bytes.Clone(body), 0, 0, 0, 0))
		var decoded bytes.Buffer
		n, e := Alone(ctx, src, &decoded, 19)
		if e != nil || n != 19 || decoded.String() != "prefix#name\x00prefix#" || src.Len() != 4 {
			t.Fatal(n, e, src.Len())
		}
		for i := 0; i < len(body); i++ {
			if !Possible(body[:i]) {
				t.Fatalf("prefix %d discarded", i)
			}
			if _, e = Alone(ctx, bytes.NewReader(body[:i]), nil, 19); e == nil {
				t.Fatalf("recognized truncated member %d", i)
			}
		}
		if _, e = Alone(ctx, bytes.NewReader(body), nil, 18); e != ErrLimit {
			t.Fatal(e)
		}
	}
	// Header-shaped words from an object archive. Reject the demonstrably
	// invalid range code without filtering an incomplete but valid header.
	noise := append(fromHex("5d000000010000000200000000000000000000000000000098"), make([]byte, 80)...)
	if Possible(noise) {
		t.Fatal("invalid object word")
	}
	if _, e := Alone(ctx, bytes.NewReader(withMarker), badSink{}, 1024); e != io.ErrClosedPipe {
		t.Fatal(e)
	}
}

type badSink struct{}

func (badSink) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestPackets(t *testing.T) {
	ctx := t.Context()
	payload := append(bytes.Clone(compressed[:len(compressed)-1]), 1, 0, 2, 'x', 'y', 'z', 2, 0, 0, 0, 0, 55)
	src := bytes.NewReader(payload)
	var decoded bytes.Buffer
	n, e := Two(ctx, src, &decoded, 4096, 1204)
	want := append(bytes.Repeat([]byte("ABCD"), 300), 'x', 'y', 'z', 0)
	if e != nil || n != int64(len(want)) || !bytes.Equal(decoded.Bytes(), want) || src.Len() != 1 {
		t.Fatal(n, e, src.Len())
	}
	for cut := 0; cut < len(payload)-1; cut++ {
		if _, e := Two(ctx, bytes.NewReader(payload[:cut]), nil, 4096, 1204); e == nil {
			t.Fatal(cut)
		}
	}
	for _, b := range [][]byte{{2, 0, 0, 3, 0}, {0x80}, {0xc0}, {3}, {0x7f}, {1, 0, 0, 3, 0x80, 0, 0, 0, 5, 0, 0, 0, 0, 0, 0, 0}, {1, 0, 0, 3, 0xa0, 0, 0, 0, 5, 0, 0, 0, 0, 0, 0, 0}} {
		if _, e = Two(ctx, bytes.NewReader(b), nil, 4096, 1024); !errors.Is(e, ErrData) {
			t.Fatal(b, e)
		}
	}
	for _, i := range []int{0, 1, 2, 3, 4, 5, 6, len(compressed) - 2} {
		b := bytes.Clone(compressed)
		if i == 0 {
			b[0] = 0x80
		} else if i == 5 {
			b[5] = 255
		} else {
			b[i] ^= 1
		}
		if _, e = Two(ctx, bytes.NewReader(b), nil, 4096, 1<<20); e == nil {
			t.Fatal(i)
		}
	}
	if _, e = Two(ctx, bytes.NewReader(compressed), nil, 4096, 1199); e != ErrLimit {
		t.Fatal(e)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = Alone(stop, bytes.NewReader(withMarker), nil, 32); e != context.Canceled {
		t.Fatal(e)
	}
	if _, e = Two(stop, bytes.NewReader(compressed), nil, 4096, 1200); e != context.Canceled {
		t.Fatal(e)
	}
}

func FuzzLZMA(f *testing.F) {
	f.Add(bytes.Clone(withMarker))
	f.Add(bytes.Clone(withoutMarker))
	f.Add(bytes.Clone(compressed))
	f.Add([]byte{1, 0, 0, 88, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<17 {
			return
		}
		const limit = 65536
		src := bytes.NewReader(b)
		n, e := Alone(t.Context(), src, nil, limit)
		if e == nil {
			end := len(b) - src.Len()
			if end < 18 || n < 0 || n > limit || !Possible(b) {
				t.Fatal(n, end)
			}
			var dst bytes.Buffer
			if m, err := Alone(t.Context(), bytes.NewReader(b[:end]), &dst, limit); err != nil || m != n || int64(dst.Len()) != n {
				t.Fatal(err, m, n)
			}
		}
		src = bytes.NewReader(b)
		if n, e = Two(t.Context(), src, nil, 4096, limit); e == nil && (n < 0 || n > limit || src.Len() == len(b)) {
			t.Fatal(n)
		}
	})
}
