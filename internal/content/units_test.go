package content

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestDecodeUnitProofValidation(t *testing.T) {
	for _, fault := range []func(*c.Extent){
		func(x *c.Extent) { x.Decoding = nil },
		func(x *c.Extent) { x.SourceID = "direct" },
		func(x *c.Extent) { x.Physical = 4 },
		func(x *c.Extent) { x.Decoding.EncodedSize++ },
		func(x *c.Extent) { x.Decoding.ActualSize = 41 },
		func(x *c.Extent) { x.Decoding.ActualSize = 68 },
		func(x *c.Extent) { x.Decoding.OutputOffset = math.MaxInt64 },
		func(x *c.Extent) { x.Decoding.Padding = 20 },
		func(x *c.Extent) { x.Decoding.PrefixPadding = 1 },
		func(x *c.Extent) { x.Decoding.Codec = "lz4"; x.Decoding.PrefixPadding = 20 },
		func(x *c.Extent) { x.Decoding.Codec = "lz4"; x.Decoding.Padding = 1 },
		func(x *c.Extent) { x.Decoding.Codec = "zstd"; x.Decoding.Padding = 1; x.Decoding.PrefixPadding = 1 },
		func(x *c.Extent) { x.Decoding.InputSHA256 = "" }, func(x *c.Extent) { x.Decoding.OutputSHA256 = "xxx" },
		func(x *c.Extent) { x.Decoding.Codec = "custom" },
		func(x *c.Extent) { x.Decoding.Inputs[0].Derivation = nil },
		func(x *c.Extent) { x.Decoding.Inputs[0].Offset++ },
		func(x *c.Extent) { x.Decoding.Inputs[0].Decoding = x.Decoding },
		func(x *c.Extent) { x.Decoding.Inputs[0].State = c.Inferred },
	} {
		x := c.Extent{Span: c.Span{Offset: 9, Length: 38}, State: c.Decoded, Decoding: &c.Decoding{
			Inputs: []c.Extent{rebuilt(0)}, Codec: "zlib", EncodedSize: 20, DecodedSize: 67, ActualSize: 67, OutputOffset: 4, InputSHA256: strings.Repeat("1", 64), OutputSHA256: strings.Repeat("a", 64)}}
		if !Decoded(x) {
			t.Fatal("valid proof rejected")
		}
		copy, n, err := ownedTrace(x)
		if err != nil || n != 5 || copy.Decoding == x.Decoding || copy.Decoding.Inputs[0].Derivation == x.Decoding.Inputs[0].Derivation {
			t.Fatal("proof ownership", n, err)
		}
		fault(&x)
		if Decoded(x) || !Decoded(copy) {
			t.Fatal("invalid proof escaped or damaged independent copy")
		}
	}
}

func TestDecodeUnitReadBoundaries(t *testing.T) {
	ctx := t.Context()
	body := bytes.Repeat([]byte("history"), 1000)
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	if _, e := w.Write(body); e != nil {
		t.Fatal(e)
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	raw := b.Bytes()
	read := func(payload []byte, alignment int64, historical bool) View {
		t.Helper()
		extent := c.Span{Length: int64(len(payload))}
		src, e := NewSource(bytes.NewReader(payload), "origin", c.ViewDescriptor{ID: "raw", Read: extent}, nil, 3, 0)
		if e != nil {
			t.Fatal(e)
		}
		var input View = src
		if historical {
			input, e = NewMapped(c.ViewDescriptor{ID: "previous", Read: extent}, []Segment{
				{Logical: c.Span{Length: 1}, State: c.Zero, Reason: "current storage default"},
				{Logical: c.Span{Offset: 1, Length: extent.Length - 1}, Physical: 1, Parent: src, State: c.Data}})
			if e != nil {
				t.Fatal(e)
			}
			input, e = NewMapped(c.ViewDescriptor{ID: "old", Read: extent}, []Segment{{Logical: extent, Parent: input, State: c.Data, Historical: true}})
			if e != nil {
				t.Fatal(e)
			}
		}
		unit, e := NewUnit(c.ViewDescriptor{ID: "file", Version: "1", Read: c.Span{Length: int64(len(body))}}, input, c.Unit{Codec: "zlib", Align: alignment, DecodedSize: int64(len(body))})
		if e != nil {
			t.Fatal(e)
		}
		return unit
	}
	view := read(raw, 0, false)
	r := c.Span{Offset: 110, Length: 31}
	stop := errors.New("stop")
	if err := view.Read(ctx, r, func(p Piece) error {
		if !bytes.Equal(p.Bytes, body[110:141]) || !Decoded(p.Extent) || len(p.Decoding.Inputs) != 1 {
			t.Fatal(p)
		}
		return stop
	}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	cancel, finish := context.WithCancel(ctx)
	finish()
	if err := view.Read(cancel, r, func(p Piece) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, data := range [][]byte{raw[:len(raw)-1], append(bytes.Clone(raw), 0), append(bytes.Clone(raw), raw...)} {
		if _, ok, e := Exact(ctx, read(data, 0, false), 110, 31); ok || e != nil {
			t.Fatal(ok, e)
		}
	}
	gap, e := Trace(ctx, read(raw, 0, true), r)
	if e != nil || gap.Missing != 31 || gap.Evidence[0].Reason != HistoricalGap || len(gap.Evidence[0].Decoding.Inputs) != 2 {
		t.Fatal(gap, e)
	}
}

func TestDecodeUnitRoundedLength(t *testing.T) {
	ctx := t.Context()
	for _, test := range []struct {
		name    string
		body    string
		minimum int64
		zeros   bool
		ok      bool
	}{
		{"exact", "abc", 3, true, true},
		{"filled", "abc\x00\x00\x00\x00\x00", 3, true, true},
		{"partial-zero-padding", "abc\x00", 3, true, false},
		{"garbage", "abc\x00\x00\x00\x00x", 3, true, false},
		{"bounded", "abcdef", 4, false, true},
		{"no-implicit-padding", "abcdef", 0, false, false},
		{"short", "abc", 4, false, false},
		{"over", "123456789", 3, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var buf bytes.Buffer
			z := zlib.NewWriter(&buf)
			if _, err := z.Write([]byte(test.body)); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			stored, err := NewSource(bytes.NewReader(buf.Bytes()), "s", c.ViewDescriptor{ID: "input", Read: c.Span{Length: int64(buf.Len())}}, nil, 20, 0)
			if err != nil {
				t.Fatal(err)
			}
			d := c.ViewDescriptor{ID: "output", Version: "u", Read: c.Span{Length: 8}}
			u, err := NewUnit(d, stored, c.Unit{Codec: "zlib", DecodedSize: 8, MinDecoded: test.minimum, ZeroTail: test.zeros})
			if err != nil {
				t.Fatal(err)
			}
			data, ok, err := Exact(ctx, u, 0, 3)
			if err != nil || ok != test.ok || ok && string(data) != "abc" {
				t.Fatal(err, ok, data)
			}
			if test.ok && len(test.body) < 8 {
				if _, ok, err := Exact(ctx, u, 7, 1); err != nil || ok {
					t.Fatal("synthesized bytes after stream", ok, err)
				}
			}
		})
	}
}
