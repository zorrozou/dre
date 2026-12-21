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

func TestLZO1X(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		raw  []byte
		want string
	}{
		{[]byte{18, 'z', 0, 0, 17, 0, 0}, "zzz"},
		{[]byte{19, 'a', 'b', 101, 0, '!', 17, 0, 0}, "ababab!"},
		{[]byte{20, 'a', 'b', 'c', 232, 0, 17, 0, 0}, "abcabcabcab"},
		{[]byte{18, 'A', 32, 1, 0, 0, 17, 0, 0}, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},
		{[]byte{21, 'A', 'B', 'C', 'D', 64, 0, 1, 'a', 'b', 'c', 'd', 17, 0, 0}, "ABCDDDDabcd"},
		{[]byte{19, 'x', 'y', 7, 0, 'a', 'b', 'c', 8, 0, 17, 0, 0}, "xyxyabcab"},
	} {
		got, e := decodeLZO1X(ctx, tc.raw, int64(len(tc.want)))
		if e != nil || string(got) != tc.want {
			t.Fatal(tc, e, string(got))
		}
		for i := 0; i < len(tc.raw); i++ {
			if b, e := decodeLZO1X(ctx, tc.raw[:i], 100); e == nil || b != nil {
				t.Fatal(i, tc, b)
			}
		}
		for _, bad := range []int64{-1, 0, int64(len(tc.want) - 1), MaxUnit + 1} {
			if b, e := decodeLZO1X(ctx, tc.raw, bad); e == nil || b != nil {
				t.Fatal(bad, tc)
			}
		}
	}
	for _, bad := range [][]byte{
		{17, 0, 0}, {17, 1, 18, 1, 17, 0, 0}, {18, 1, 17, 0, 0, 0}, {18, 1, 17, 1, 0}, {18, 1, 18, 0, 0},
		{18, 1, 16, 1, 0, 0}, {18, 1, 17, 4, 0, 17, 0, 0}, {18, 1, 32, 0, 0, 0}, {18, 1, 4, 0, 17, 0, 0},
		{18, 1, 100, 0, 17, 0, 0}, {18, 1, 33, 4, 0, 17, 0, 0}, {21, 1, 2, 3, 4, 0, 0, 17, 0, 0},
		{18, 1, 67, 0, 17, 0, 0}, bytes.Repeat([]byte{0}, MaxUnit+1), bytes.Repeat([]byte{0}, 4097),
	} {
		if b, e := decodeLZO1X(ctx, bad, 1024); e == nil || b != nil {
			t.Fatal(len(bad), b)
		}
	}
	for _, bad := range []c.Unit{{Codec: "lzo1x", Align: 16}, {Codec: "lzo1x", PrefixAlign: 16}} {
		if UnitAlignment(bad, 16) {
			t.Fatal(bad)
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if b, e := decodeLZO1X(stopped, []byte{18, 42, 17, 0, 0}, 1); b != nil || e != context.Canceled {
		t.Fatal(b, e)
	}
}

func TestLibLZO1X(t *testing.T) {
	path := os.Getenv("DRE_LZO1X_CASES")
	if path == "" {
		t.Skip("set by test/lzo1x.py")
	}
	r, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	var count, total int64
	for {
		var n [2]uint32
		e = binary.Read(r, binary.BigEndian, &n)
		if e == io.EOF {
			break
		}
		if e != nil || n[0] > MaxUnit || n[1] > MaxUnit || n[0] == 0 || n[1] == 0 {
			t.Fatal(n, e)
		}
		src, want := make([]byte, n[0]), make([]byte, n[1])
		if _, e = io.ReadFull(r, src); e != nil {
			t.Fatal(e)
		}
		if _, e = io.ReadFull(r, want); e != nil {
			t.Fatal(e)
		}
		got, e := decodeLZO1X(t.Context(), src, int64(n[1]))
		if e != nil || !bytes.Equal(got, want) {
			t.Fatal(count, n, e)
		}
		if x, e := decodeLZO1X(t.Context(), src, int64(n[1])-1); e == nil || x != nil {
			t.Fatal("short limit", count)
		}
		if x, e := decodeLZO1X(t.Context(), append(src, 0), int64(n[1])); e == nil || x != nil {
			t.Fatal("extra input", count)
		}
		count++
		total += int64(n[1])
	}
	if count < 2100 {
		t.Fatal(count)
	}
	t.Logf("LZO1X %d streams, %d bytes, reduced and excess checks passed", count, total)
}

func FuzzLZO1X(f *testing.F) {
	f.Add([]byte{18, 0, 17, 0, 0}, uint16(22))
	f.Add([]byte{21, 1, 2, 3, 4, 32, 1, 5, 0, 0, 17, 0, 0}, uint16(255))
	f.Fuzz(func(t *testing.T, src []byte, width uint16) {
		if len(src) == 0 || len(src) > 8192 {
			return
		}
		limit := int64(width%8192) + 1
		out, e := decodeLZO1X(t.Context(), src, limit)
		if e != nil && out != nil || e == nil && (len(out) == 0 || int64(len(out)) > limit) {
			t.Fatal(len(out), limit, e)
		}
		// Encode a periodic sample with an extended length and overlapping
		// references. Build the expected bytes without reading the decoder.
		d := 1 + int(src[0])%min(238, len(src))
		run := int(width)%8192 + 34
		q := run - 34
		enc := append([]byte{byte(17 + d)}, src[:d]...)
		enc = append(enc, 32)
		enc = append(enc, make([]byte, q/255)...)
		enc = append(enc, byte(q%255+1), byte((d-1)*4), byte((d-1)>>6), 17, 0, 0)
		want := bytes.Repeat(src[:d], run/d+2)[:d+run]
		b, e := decodeLZO1X(t.Context(), enc, int64(len(want)))
		if e != nil || !bytes.Equal(b, want) {
			t.Fatal(d, run, e)
		}
	})
}
