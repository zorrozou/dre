package content

import (
	"bytes"
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"reflect"
	"testing"
)

func TestConditionalReadRemainsUnobserved(t *testing.T) {
	const n = 128<<10 + 11
	span := c.Span{Length: n + 10}
	m, e := NewMapped(c.ViewDescriptor{ID: "demo", Read: span}, []Segment{
		{Logical: c.Span{Length: 3}, State: c.Zero, Reason: "hole"},
		{Logical: c.Span{Offset: 3, Length: n}, State: c.AssumedZero, Reason: "between pages"},
		{Logical: c.Span{Offset: n + 3, Length: 7}, State: c.Missing, Reason: "missing member"},
	})
	if e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	cov, e := Trace(ctx, m, span)
	if e != nil || cov.Inferred != n || cov.KnownZero != 3 || cov.Missing != 7 {
		t.Fatal(cov, e)
	}
	if _, ok, e := Exact(ctx, m, 0, n+3); ok || e != nil {
		t.Fatal(ok, e)
	}
	if e = m.Read(ctx, c.Span{Offset: 3, Length: n}, func(p Piece) error {
		actual, e := Observed(p)
		if e != nil || actual || p.State != c.AssumedZero || len(p.Bytes) > 0 {
			t.Fatal(p, e)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	render := ZeroHypothesis{View: m}
	b, ok, e := Exact(ctx, render, 0, n+3)
	if e != nil || !ok || !bytes.Equal(b, make([]byte, n+3)) {
		t.Fatal(ok, e, len(b))
	}
	if _, ok, e = Exact(ctx, render, 0, n+4); ok || e != nil {
		t.Fatal(ok, e)
	}
	if _, e = Trace(ctx, render, span); !errors.Is(e, c.ErrRange) {
		t.Fatal(e)
	}
	if _, ok, e = Exact(ctx, m, n-1, 4); ok || e != nil {
		t.Fatal(ok, e)
	}
}

func TestNoHypothesisFromMissingOrAddresses(t *testing.T) {
	for _, state := range []c.State{c.Missing, c.Unreadable, c.Inferred, c.Zero, c.Data} {
		in := Piece{Extent: c.Extent{State: state, Span: c.Span{Length: 32}, Reason: "sample"}}
		got, e := RenderAssumption(in)
		if e != nil || !reflect.DeepEqual(got, in) {
			t.Fatal(got, e)
		}
	}
	for i := 0; i < 9; i++ {
		in := Piece{Extent: c.Extent{State: c.AssumedZero, Span: c.Span{Length: 3}, Reason: "sample"}}
		switch i {
		case 0:
			in.Physical = 4
		case 1:
			in.SourceID = "disk"
		case 2:
			in.Reason = ""
		case 3:
			in.Length = 0
		case 4:
			in.Length = 65537
		case 5:
			in.Bytes = []byte{0, 0, 0}
		case 6:
			in.Mapping = &c.Mapping{}
		case 7:
			in.Derivation = &c.Derivation{}
		case 8:
			in.Decoding = &c.Decoding{}
		}
		if _, e := RenderAssumption(in); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(i, e)
		}
	}
}
