package export

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type windowProbe struct {
	content.View
	raw   []byte
	kind  string
	reads []c.Span
}

func (v *windowProbe) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	v.reads = append(v.reads, w)
	for i := w.Offset; i < w.End(); i++ {
		a := content.Piece{Extent: c.Extent{Span: c.Span{Offset: i, Length: 1}, State: c.Data}, Bytes: v.raw[i : i+1]}
		if i == w.End()-1 {
			switch v.kind {
			case "missing":
				a.State = c.Missing
			case "zero":
				a.State = c.Zero
			case "assumed":
				a.State = c.AssumedZero
			case "short":
				return nil
			case "empty":
				a.Bytes = nil
			case "order":
				a.Offset--
			case "past":
				a.Offset++
			case "error":
				return c.ErrBudget
			case "rebuilt":
				a.State = c.Rebuilt
			case "decoded":
				a.State = c.Decoded
			}
		}
		if e := emit(a); e != nil {
			return e
		}
	}
	return nil
}

func TestReadSampleProofAndBoundaries(t *testing.T) {
	raw := []byte("abcdefghijklmnop")
	v := &windowProbe{raw: raw}
	p := Part{ID: "object", Source: c.Span{Offset: 4, Length: 8}, Logical: c.Span{Offset: math.MaxInt64 - 8, Length: 8}, View: v}
	region := c.Span{Offset: math.MaxInt64 - 5, Length: 4}
	for _, bad := range []c.Span{{}, {Offset: -2, Length: 4}, {Offset: math.MaxInt64 - 9, Length: 4}, {Offset: math.MaxInt64 - 1, Length: 2}} {
		if a, e := p.ReadSample(t.Context(), bad); e == nil || a.Bytes != nil {
			t.Fatal(a, e)
		}
	}
	if len(v.reads) != 0 {
		t.Fatal(v.reads)
	}
	ok, e := p.ReadSample(t.Context(), region)
	if e != nil || !bytes.Equal(ok.Bytes, raw[7:11]) || len(v.reads) != 1 || v.reads[0] != (c.Span{Offset: 7, Length: 4}) {
		t.Fatal(e, ok, v.reads)
	}
	h := sha256.Sum256(raw[4:12])
	p.Expected = hex.EncodeToString(h[:])
	a, e := p.ReadSample(t.Context(), region)
	if e != nil || !bytes.Equal(a.Bytes, ok.Bytes) || v.reads[1] != p.Source {
		t.Fatal(a, e)
	}
	v.raw[4] ^= 1
	if a, e = p.ReadSample(t.Context(), region); !errors.Is(e, c.ErrIdentity) || a.Bytes != nil {
		t.Fatal(a, e)
	}
	p.Expected = ""
	for _, v.kind = range []string{"missing", "zero", "assumed", "short", "empty", "order", "past", "error", "rebuilt", "decoded"} {
		if a, e = p.ReadSample(t.Context(), region); e == nil || a.Bytes != nil {
			t.Fatal(v.kind, e, a)
		}
	}
}

func FuzzReadSample(f *testing.F) {
	f.Add(int64(17), int64(2), int64(1))
	f.Add(int64(math.MaxInt64-63), int64(math.MaxInt64-4), int64(4))
	f.Add(int64(0), int64(1), int64(57))
	f.Fuzz(func(t *testing.T, base, off, n int64) {
		data := []byte("A deterministic synthetic window over a bounded source for exact comparison.")
		v := &windowProbe{raw: data}
		p := Part{ID: "item", View: v, Source: c.Span{Offset: 7, Length: 63}, Logical: c.Span{Offset: base, Length: 63}}
		got, e := p.ReadSample(t.Context(), c.Span{Offset: off, Length: n})
		want := base >= 0 && base <= math.MaxInt64-63 && off >= base && off-base < 63 && n > 0 && n <= 63-(off-base)
		if !want {
			if e == nil || got.Bytes != nil || len(v.reads) > 0 {
				t.Fatal(e, got)
			}
			return
		}
		at := 7 + (off - base)
		if e != nil || !bytes.Equal(got.Bytes, data[at:at+n]) || len(v.reads) != 1 || v.reads[0] != (c.Span{Offset: at, Length: n}) {
			t.Fatal(e, got, v.reads)
		}
	})
}
