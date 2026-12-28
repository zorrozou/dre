package zstd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

func TestStreamEnd(t *testing.T) {
	for _, tc := range []struct {
		hex   string
		n     int64
		check bool
	}{
		{sampleABC, 120, true}, {sampleHuffman, 140, true},
		{"28b52ffd0400550000186162630100d2d40d01e599dbf8", 120, true},
		{"28b52ffd20091800006162631a0000442d00001878797a00", 9, false},
		{"28b52ffd2000010000", 0, false},
		{"28b52ffd240001000099e9d851", 0, true},
		{"28b52ffd0000010000", 0, false},
		{"28b52ffd020000000900007a", 1, false},
		{"28b52ffde30000000001000000000000000900007a", 1, false},
	} {
		b := vector(tc.hex)
		src := bytes.NewReader(append(bytes.Clone(b), b...))
		frame, e := CheckFrame(t.Context(), iotest.OneByteReader(src), max(tc.n, 1))
		if e != nil || frame.Size != tc.n || frame.Checksum != tc.check || src.Len() != len(b) {
			t.Fatal(tc, frame, e, src.Len())
		}
		for n := 0; n < len(b); n++ {
			got, e := CheckFrame(t.Context(), bytes.NewReader(b[:n]), 1024)
			if e == nil || got != (Frame{}) {
				t.Fatal(tc, n, got, e)
			}
		}
		if tc.n > 1 {
			if _, err := CheckFrame(t.Context(), bytes.NewReader(b), tc.n-1); !errors.Is(err, ErrSize) {
				t.Fatal(tc, err)
			}
		}
	}
}

func TestStreamStops(t *testing.T) {
	for _, tc := range []struct {
		hex string
		err error
	}{
		{"28b52ffd21010109000061", ErrDictionary},
		{"28b52ffd006909000061", ErrWindow},
		{"28b52ffd280109000061", ErrInvalid},
		{"28b52ffd2001070000", ErrInvalid},
		{"28b52ffd2001090000", io.EOF},
		{"28b52ffd200209000061", ErrInvalid},
		{"28b52ffd2478550000186162630100d2d40d01e599dbf9", ErrChecksum},
	} {
		src := bytes.NewReader(vector(tc.hex))
		got, e := CheckFrame(t.Context(), src, 65536)
		if !errors.Is(e, tc.err) || got != (Frame{}) {
			t.Fatal(tc, got, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := CheckFrame(ctx, nil, 1); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	sentinel := errors.New("read denied")
	src := io.MultiReader(bytes.NewReader(vector(sampleABC)[:13]), iotest.ErrReader(sentinel))
	if _, e := CheckFrame(t.Context(), src, 65536); !errors.Is(e, sentinel) {
		t.Fatal(e)
	}
}

func FuzzCheckFrame(f *testing.F) {
	for _, s := range []string{sampleABC, sampleHuffman, "28b52ffd240001000099e9d851", "28b52ffd20091800006162631a0000442d00001878797a00"} {
		p := vector(s)
		f.Add(p)
		f.Add(p[9:])
	}
	f.Fuzz(func(t *testing.T, p []byte) {
		if len(p) > 8192 {
			return
		}
		for _, src := range [][]byte{p, wrap(p)} {
			r := bytes.NewReader(src)
			result, e := CheckFrame(t.Context(), r, 4096)
			if e != nil {
				if result != (Frame{}) {
					t.Fatal(result)
				}
				continue
			}
			n := len(src) - r.Len()
			if n < 9 || result.Size > 4096 {
				t.Fatal(n, result)
			}
			again, err := CheckFrame(t.Context(), bytes.NewReader(src[:n]), 4096)
			if again != result || err != nil {
				t.Fatal(again, err)
			}
			if _, err = CheckFrame(t.Context(), bytes.NewReader(src[:n-1]), 4096); err == nil {
				t.Fatal("missing final byte")
			}
			if result.Size > 0 {
				plain, read, err := Decode(t.Context(), src[:n], 4096)
				if err != nil || int64(len(plain)) != result.Size || read != n {
					t.Fatal(read, n, len(plain), result, err)
				}
			}
		}
	})
}
