package export

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func trimDigest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func FuzzTrimCopy(fz *testing.F) {
	fz.Add([]byte("\x00\x00a\x00b\x00"), byte(1), byte(5))
	fz.Add([]byte("no edge zeros"), byte(55), byte(0))
	fz.Add(bytes.Repeat([]byte{0}, 109), byte(10), byte(127))
	fz.Add(append(append([]byte{0, 1}, make([]byte, 35000)...), 2, 0), byte(255), byte(31))
	fz.Fuzz(func(t *testing.T, data []byte, chunk, prefix byte) {
		if len(data) == 0 || len(data) > 65536 {
			return
		}
		raw := append(bytes.Repeat([]byte{11}, int(prefix)), data...)
		raw = append(raw, 33)
		v, e := content.NewSource(bytes.NewReader(raw), "m", c.ViewDescriptor{ID: "v", Read: c.Span{Length: int64(len(raw))}}, nil, 1+int64(chunk), 0)
		if e != nil {
			t.Fatal(e)
		}
		n := int64(len(data))
		p := Part{View: v, ID: "one", Name: "one.part", Source: c.Span{Offset: int64(prefix), Length: n}, Logical: c.Span{Offset: math.MaxInt64 - n, Length: n}}
		original := p
		d, sum, e := TrimCopy(t.Context(), p)
		if e != nil || p != original || sum != trimDigest(data) {
			t.Fatalf("original or digest %v", e)
		}
		want := bytes.Trim(data, "\x00")
		if len(want) == 0 {
			if d.Name != "" {
				t.Fatal("all zero copy")
			}
			return
		}
		a, b := int64(bytes.Index(data, want)), int64(len(want))
		if d.Logical.Offset != p.Logical.Offset+a || d.Logical.Length != b || d.Source.Offset != p.Source.Offset+a || d.Source.Length != b || d.ID != p.ID ||
			d.Name != "one.part.trimmed" || d.Expected != trimDigest(want) || !bytes.Equal(raw[d.Source.Offset:d.Source.End()], want) {
			t.Fatalf("range %+v", d)
		}
	})
}

func TestTrimRejectsChangedProofAndGaps(t *testing.T) {
	data := []byte{0, 2, 3, 0, 0, 4, 0}
	w := c.Span{Length: int64(len(data))}
	for _, gap := range [][]c.Span{nil, {{Length: 1}}, {{Offset: 3, Length: 1}}, {{Offset: 6, Length: 1}}} {
		v, e := content.NewSource(bytes.NewReader(data), "m", c.ViewDescriptor{ID: "v", Read: w}, gap, 2, 0)
		if e != nil {
			t.Fatal(e)
		}
		p := Part{View: v, Name: "one.part", ID: "one", Source: w, Logical: w}
		if gap == nil {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, _, e := TrimCopy(ctx, p); !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			p.AssumedZero = 1
			if _, _, e := TrimCopy(t.Context(), p); !errors.Is(e, c.ErrGrant) {
				t.Fatal(e)
			}
			p.AssumedZero = 0
			p.Expected = trimDigest([]byte{1})
		}
		if _, _, e := TrimCopy(t.Context(), p); !errors.Is(e, c.ErrIdentity) {
			t.Fatalf("gap %v: %v", gap, e)
		}
	}
}

func TestTrimDecodedUnits(t *testing.T) {
	ctx := t.Context()
	var packed bytes.Buffer
	var runs []c.Run
	var original []byte
	for _, b := range [][]byte{{0, 0, 0, 0}, {0, 0, 75, 0, 76}, {0, 0, 81, 0, 0}, {0, 0, 0}} {
		start := packed.Len()
		w := zlib.NewWriter(&packed)
		if _, e := w.Write(b); e != nil {
			t.Fatal(e)
		}
		if e := w.Close(); e != nil {
			t.Fatal(e)
		}
		n := int64(len(b))
		u := c.Unit{Codec: "zlib", Inputs: []c.EncodedRange{{Member: "data", Physical: int64(start), Length: int64(packed.Len() - start)}}, DecodedSize: n}
		runs = append(runs, c.Run{Span: c.Span{Offset: int64(len(original)), Length: n}, State: c.Decoded, Unit: &u})
		original = append(original, b...)
	}
	size := int64(packed.Len())
	raw, e := f.ReaderView("disk", "1", bytes.NewReader(packed.Bytes()), size, nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("volume", "v", []f.Member{{ID: "data", Role: "data", Version: "1", Size: size, View: raw}})
	if e != nil {
		t.Fatal(e)
	}
	item := c.Object{Status: f.Live, Size: int64(len(original)), Runs: runs}
	view, e := vol.MapObject("one", item)
	if e != nil {
		t.Fatal(e)
	}
	x := c.Candidate{File: &item}
	w := c.Span{Length: item.Size}
	if e = view.Read(ctx, w, func(p content.Piece) error { x.Content = append(x.Content, p.Extent); return nil }); e != nil {
		t.Fatal(e)
	}
	read, e := checkUnits(view, x)
	if e != nil {
		t.Fatal(e)
	}
	p := Part{View: read, ID: "one", Name: "one.bin", Source: w, Logical: w}
	// A cap inside a compressed unit retains the full decoder digest and
	// all input identities. The unbounded view must remain unchanged.
	for bound := int64(1); bound < w.Length; bound++ {
		prefix := p
		if e := prefix.LimitPrefix(bound); e != nil {
			t.Fatal(bound, e)
		}
		got, ok, e := f.Exact(ctx, prefix.View, 0, bound)
		if e != nil || !ok || !bytes.Equal(got, original[:bound]) || prefix.LimitedFrom != w.Length {
			t.Fatal(bound, e)
		}
		for _, proof := range prefix.View.(checkedUnits).proofs {
			proof.OutputSHA256 = trimDigest(nil)
			break
		}
		if _, _, e = f.Exact(ctx, prefix.View, 0, bound); !errors.Is(e, c.ErrIdentity) {
			t.Fatal("changed decoder digest", bound, e)
		}
	}
	for _, bound := range []int64{-1, 0, w.Length, w.Length + 1} {
		bad := p
		if e := bad.LimitPrefix(bound); !errors.Is(e, c.ErrGrant) {
			t.Fatal(bound, e)
		}
	}
	d, sum, e := TrimCopy(ctx, p)
	want := bytes.Trim(original, "\x00")
	if e != nil || sum != trimDigest(original) || d.Expected != trimDigest(want) {
		t.Fatalf("check %v", e)
	}
	got, ok, e := f.Exact(ctx, d.View, d.Source.Offset, d.Source.Length)
	if e != nil || !ok || !bytes.Equal(want, got) {
		t.Fatalf("window %v %v %v", got, ok, e)
	}
	if _, _, e = f.Exact(ctx, p.View, d.Source.Offset, d.Source.Length); !errors.Is(e, c.ErrIdentity) {
		t.Fatal("original proof must remain exact", e)
	}
	proof := d.View.(checkedUnits)
	for _, unit := range proof.proofs {
		unit.OutputSHA256 = trimDigest(nil)
		break
	}
	if _, _, e = f.Exact(ctx, d.View, d.Source.Offset, d.Source.Length); !errors.Is(e, c.ErrIdentity) {
		t.Fatal("wrong unit digest accepted", e)
	}
}
