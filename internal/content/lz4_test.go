package content

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestLZ4Examples(t *testing.T) {
	ctx := t.Context()
	block := []byte{0x13, 'a', 1, 0, 0x50, 1, 2, 3, 4, 5}
	got, e := decodeLZ4(ctx, block, 13)
	if e != nil || !bytes.Equal(got, []byte("aaaaaaaa\x01\x02\x03\x04\x05")) {
		t.Fatal(got, e)
	}
	for _, data := range [][]byte{{0}, {0xf0}, {0xf0, 255}, {0x11, 42, 0, 0}, {0x1f, 42, 1, 0, 255}, {0x13, 'a', 2, 0, 0x50, 1, 2, 3, 4, 5}, {0x13, 'a', 0, 0, 0x50, 1, 2, 3, 4, 5}, {0x13, 'a', 1, 0, 0x40, 1, 2, 3, 4}, {0x12, 'a', 1, 0, 0x50, 1, 2, 3, 4, 5}, append(block, 0), {0x10, 1, 1}} {
		if x, e := decodeLZ4(ctx, data, 32); e == nil || len(x) != 0 {
			t.Fatal(data, e, x)
		}
	}
	for _, size := range []int64{-1, 0, 1, 12, MaxUnit + 1} {
		if _, e := decodeLZ4(ctx, block, size); e == nil {
			t.Fatal(size)
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := decodeLZ4(stopped, block, 13); e != context.Canceled {
		t.Fatal(e)
	}
	for _, bad := range []c.Unit{{Codec: "lz4", Align: 16}, {Codec: "lz4", PrefixAlign: 3}, {Codec: "zlib", PrefixAlign: 4}, {Codec: "lz4", PrefixAlign: 32}, {Codec: "lz4", Align: 8, PrefixAlign: 8}} {
		if UnitAlignment(bad, 16) {
			t.Fatal(bad)
		}
	}
}

// The producer is the independent system liblz4 on the isolated lab.
func TestLibLZ4(t *testing.T) {
	file := os.Getenv("DRE_LZ4_CASES")
	if file == "" {
		t.Skip("set by test/lz4.py")
	}
	r, e := os.Open(file)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	var count, total int
	for {
		var sizes [2]uint32
		e = binary.Read(r, binary.BigEndian, &sizes)
		if e == io.EOF {
			break
		}
		if e != nil || sizes[0] > MaxUnit || sizes[1] > MaxUnit {
			t.Fatal(e, sizes)
		}
		src, want := make([]byte, sizes[0]), make([]byte, sizes[1])
		if _, e = io.ReadFull(r, src); e != nil {
			t.Fatal(e)
		}
		if _, e = io.ReadFull(r, want); e != nil {
			t.Fatal(e)
		}
		got, e := decodeLZ4(t.Context(), src, int64(len(want)))
		if e != nil || !bytes.Equal(got, want) {
			t.Fatal(count, sizes, e)
		}
		if _, e = decodeLZ4(t.Context(), src, int64(len(want)-1)); e == nil {
			t.Fatal("overflow", sizes)
		}
		count++
		total += len(want)
	}
	if count < 1024 {
		t.Fatal(count)
	}
	t.Logf("LZ4 independent raw blocks %d originals %d bytes, also rejected %d reduced bounds", count, total, count)
}

func FuzzLZ4(f *testing.F) {
	f.Add([]byte{0x13, 42, 1, 0, 0x50, 1, 2, 3, 4, 5}, uint16(13))
	f.Add([]byte("abcdefghijklmnop"), uint16(19))
	f.Fuzz(func(t *testing.T, b []byte, limit uint16) {
		if len(b) > 2048 || len(b) == 0 {
			return
		}
		out, e := decodeLZ4(t.Context(), b, int64(limit%4096+1))
		if e == nil && (len(out) > int(limit%4096)+1 || len(out) == 0) {
			t.Fatal(len(out), limit)
		}
		// Construct overlap cases with an independent byte-at-a-time repeat.
		n := int(limit)%1900 + 7
		dist := int(b[0])%min(len(b), 14) + 1
		want := append([]byte(nil), b[:dist]...)
		for i := 0; i < n; i++ {
			want = append(want, want[i])
		}
		want = append(want, 1, 2, 3, 4, 5)
		enc := append([]byte{byte(dist<<4 | min(15, n-4))}, b[:dist]...)
		enc = append(enc, byte(dist), 0)
		if n >= 19 {
			q := n - 19
			for q >= 255 {
				enc = append(enc, 255)
				q -= 255
			}
			enc = append(enc, byte(q))
		}
		enc = append(enc, 0x50, 1, 2, 3, 4, 5)
		got, e := decodeLZ4(t.Context(), enc, int64(len(want)))
		if e != nil || !bytes.Equal(got, want) {
			t.Fatal(e, n, dist)
		}
	})
}
