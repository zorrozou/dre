package content

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"context"
	"encoding/binary"
	"io"
	"os"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestDeflate(t *testing.T) {
	var b bytes.Buffer
	src := bytes.Repeat([]byte("records"), 500)
	u := unitView{codec: "deflate", minimum: int64(len(src)), d: c.ViewDescriptor{Read: c.Span{Length: int64(len(src))}}}
	z := zlib.NewWriter(&b)
	z.Write(src)
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	if out, _, e := u.decode(t.Context(), b.Bytes()); out != nil || e != c.ErrCorrupt {
		t.Fatal("accepted wrapper")
	}
	for _, level := range []int{flate.NoCompression, flate.BestSpeed, flate.BestCompression, flate.HuffmanOnly} {
		b.Reset()
		w, e := flate.NewWriter(&b, level)
		if e != nil {
			t.Fatal(e)
		}
		w.Write(src)
		if e = w.Close(); e != nil {
			t.Fatal(e)
		}
		p := b.Bytes()
		out, pad, e := u.decode(t.Context(), p)
		if e != nil || pad != 0 || !bytes.Equal(out, src) {
			t.Fatal(e, pad, len(out))
		}
		for _, invalid := range [][]byte{p[:len(p)-1], append(bytes.Clone(p), p...), append(bytes.Clone(p), 0)} {
			if out, pad, e := u.decode(t.Context(), invalid); out != nil || pad != 0 || e != c.ErrCorrupt {
				t.Fatal("accepted invalid block")
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if out, _, e := u.decode(ctx, p); e != context.Canceled || out != nil {
			t.Fatal(e)
		}
	}
}

func TestDeflateReference(t *testing.T) {
	path := os.Getenv("DRE_RAW_DEFLATE")
	if path == "" {
		t.Skip("set by test/deflate.py")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	total, count, encoded := 0, 0, 0
	modes := [4]int{}
	for {
		var sizes [2]uint32
		if e := binary.Read(f, binary.BigEndian, &sizes); e != nil {
			if e == io.EOF {
				break
			}
			t.Fatal(e)
		}
		if min(sizes[0], sizes[1]) < 1 || max(sizes[0], sizes[1]) > MaxUnit {
			t.Fatal(sizes)
		}
		data, want := make([]byte, sizes[0]), make([]byte, sizes[1])
		if _, e = io.ReadFull(f, data); e != nil {
			t.Fatal(e)
		}
		if _, e = io.ReadFull(f, want); e != nil {
			t.Fatal(e)
		}
		modes[(data[0]>>1)&3]++
		u := unitView{codec: "deflate", minimum: int64(len(want)), d: c.ViewDescriptor{Read: c.Span{Length: int64(len(want))}}}
		got, _, err := u.decode(t.Context(), data)
		if !bytes.Equal(got, want) || err != nil {
			t.Fatal(count, len(got), sizes, err)
		}
		if _, _, err = u.decode(t.Context(), data[:len(data)-1]); err != c.ErrCorrupt {
			t.Fatal("accepted short input", count)
		}
		u.d.Read.Length--
		u.minimum--
		if _, _, err = u.decode(t.Context(), data); err != c.ErrCorrupt {
			t.Fatal("accepted excess output", count)
		}
		count++
		total += len(want)
		encoded += len(data)
	}
	if count != 1048 || modes[3] != 0 || min(modes[0], modes[1], modes[2]) == 0 {
		t.Fatal(count, modes)
	}
	t.Log("independent raw deflate", count, "encoded", encoded, "output", total, "initial block types", modes)
}

func FuzzDeflateUnit(f *testing.F) {
	f.Add([]byte{75, 76, 74, 6, 0}, uint16(3))
	f.Add([]byte{1, 3, 0, 252, 255, 97, 98, 99}, uint16(3))
	f.Fuzz(func(t *testing.T, p []byte, size uint16) {
		if len(p) < 1 || len(p) > 8192 || size == 0 {
			return
		}
		v := unitView{codec: "deflate", d: c.ViewDescriptor{Read: c.Span{Length: int64(size)}}, minimum: 1}
		got, tail, e := v.decode(t.Context(), p)
		if e != nil {
			if got != nil || tail != 0 {
				t.Fatal(e)
			}
			return
		}
		if len(got) < 1 || len(got) > int(size) || tail != 0 {
			t.Fatal(len(got), tail)
		}
		if _, _, e = v.decode(t.Context(), append(bytes.Clone(p), 0)); e != c.ErrCorrupt {
			t.Fatal("unexpected suffix")
		}
		if _, _, e = v.decode(t.Context(), p[:len(p)-1]); e != c.ErrCorrupt {
			t.Fatal("short input")
		}
	})
}
