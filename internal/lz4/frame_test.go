package lz4

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"github.com/zorrozou/dre/internal/xxh32"
)

// Independently decoded with liblz4. The last compressed block refers
// to both earlier raw blocks, including one only four bytes long.
const linked = "04224d185440ae040000806c656674c3e1b40b05000080726967687416d1e8c209000000050900506162636465e5a57422000000002509fcf9"
const zeroBlock = "04224d187440bd00000080055dcc0201000000003eb065cf00000000055dcc02"

func data(s string) []byte {
	p, e := hex.DecodeString(s)
	if e != nil {
		panic(e)
	}
	return p
}

func TestFrameBoundaries(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		size  int64
		check bool
	}{
		{linked, 23, true}, {zeroBlock, 0, true}, {"04224d1860408200000000", 0, false},
		{"04224d187040ad040000806c656674c3e1b40b05000080726967687416d1e8c2080000807465726d696e616c1059ac2c00000000", 17, false}, {"04224d187440bd040000806c656674c3e1b40b05000080726967687416d1e8c2080000807465726d696e616c1059ac2c00000000432b1147", 17, true},
	} {
		raw := data(tc.raw)
		reader := bytes.NewReader(bytes.Repeat(raw, 2))
		frame, e := CheckFrame(t.Context(), iotest.OneByteReader(reader), max(1, tc.size))
		if e != nil || frame.Size != tc.size || frame.ContentChecksum != tc.check || reader.Len() != len(raw) {
			t.Fatal(tc, frame, e, reader.Len())
		}
		for n := 0; n < len(raw); n++ {
			got, e := CheckFrame(t.Context(), bytes.NewReader(raw[:n]), 65536)
			if e == nil || got != (Frame{}) {
				t.Fatal(n, got, e)
			}
		}
	}
	for _, pair := range []struct {
		at   int
		want error
	}{{6, ErrHeader}, {12, ErrBlock}, {27, ErrBlock}, {-1, ErrContent}} {
		p := data(linked)
		p[(len(p)+pair.at)%len(p)] ^= 1
		got, e := CheckFrame(t.Context(), bytes.NewReader(p), 100)
		if !errors.Is(e, pair.want) || got != (Frame{}) {
			t.Fatal(pair, got, e)
		}
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := CheckFrame(stopped, nil, 123); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	issue := errors.New("source failed")
	source := io.MultiReader(bytes.NewReader(data(linked)[:40]), iotest.ErrReader(issue))
	if _, e := CheckFrame(t.Context(), source, 123); !errors.Is(e, issue) {
		t.Fatal(e)
	}
}

func TestFrameInvalid(t *testing.T) {
	for _, i := range []int{0, 4, 5, 7, 8, 9, 10, 36} {
		p := data(linked)
		p[i] ^= 0xff
		if _, e := CheckFrame(t.Context(), bytes.NewReader(p), 100); e == nil {
			t.Fatal(i)
		}
	}
	p := data(linked)
	p[4] |= 32
	p[6] = byte(xxh32.Checksum(p[4:6]) >> 8)
	if _, e := CheckFrame(t.Context(), bytes.NewReader(p), 100); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	if _, e := CheckFrame(t.Context(), bytes.NewReader(data(linked)), 22); !errors.Is(e, ErrLimit) {
		t.Fatal(e)
	}
}

func FuzzLZ4Frame(f *testing.F) {
	for _, v := range []string{linked, zeroBlock, "04224d1860408200000000", "04224d187440bd040000806c656674c3e1b40b05000080726967687416d1e8c2080000807465726d696e616c1059ac2c00000000432b1147"} {
		f.Add(data(v))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 8192 {
			return
		}
		// Reach the block reader even with a random corpus prefix.
		wrapped := data("04224d1860408200000000")
		binary.LittleEndian.PutUint32(wrapped[7:], uint32(len(src)))
		wrapped = append(wrapped, src...)
		wrapped = append(wrapped, 0, 0, 0, 0)
		for _, p := range [][]byte{src, wrapped} {
			r := bytes.NewReader(p)
			first, e := CheckFrame(t.Context(), r, 8192)
			if e != nil {
				if first != (Frame{}) {
					t.Fatal(first, e)
				}
				continue
			}
			n := len(p) - r.Len()
			if first.Size > 8192 || n < 11 {
				t.Fatal(first, n)
			}
			x, e := CheckFrame(t.Context(), bytes.NewReader(p[:n]), max(1, first.Size))
			if e != nil || x != first {
				t.Fatal(x, e, first)
			}
			if _, e = CheckFrame(t.Context(), bytes.NewReader(p[:n-1]), 8192); e == nil {
				t.Fatal("truncated")
			}
		}
	})
}
