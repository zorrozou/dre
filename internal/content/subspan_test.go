package content

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func subspanProof() Piece {
	m := &c.Mapping{View: "outer", Kind: "thin-data", Logical: 57, Parent: "array", Address: 8300, Record: 8192, Next: &c.Mapping{View: "inner", Kind: "linear", Logical: 8300, Parent: "blocks", Address: 70100}}
	d := &c.Derivation{View: "array", Method: "raid-p",
		Stripe: &c.StripePosition{Logical: 8300, Number: 1, Columns: 2, Chunk: 4096},
		Inputs: []c.Contribution{
			{Slot: 0, Role: "target", State: c.Missing},
			{Slot: 1, Role: "data", SourceID: "a", Physical: 92, State: c.Data, Mapping: &c.Mapping{View: "a", Kind: "offset", Logical: 31, Parent: "a-raw", Address: 92}},
			{Slot: 2, Role: "p", SourceID: "b", Physical: 701, State: c.Data},
		}}
	return Piece{Extent: c.Extent{Span: c.Span{Offset: 57, Length: 120}, Mapping: m, Derivation: d, State: c.Rebuilt}, Bytes: bytes.Repeat([]byte{123}, 120)}
}

func TestSubspanRebuilt(t *testing.T) {
	p := subspanProof()
	for _, delta := range []int64{0, 7, 119} {
		w := c.Span{Offset: p.Offset + delta, Length: p.Length - delta}
		sub, e := p.Subspan(w)
		if e != nil || sub.Span != w || !Reconstructed(sub.Extent) || int64(cap(sub.Bytes)) != w.Length || !bytes.Equal(sub.Bytes, p.Bytes[delta:]) {
			t.Fatal(sub, e)
		}
		m, d := sub.Mapping, sub.Derivation
		if m.Logical != 57+delta || m.Address != 8300+delta || m.Record != 8192 || m.Next.Address != 70100+delta || m.Next.Logical != 8300+delta {
			t.Fatal(m)
		}
		if d.Stripe.Logical != 8300+delta || d.Inputs[0].Physical != 0 || d.Inputs[1].Physical != 92+delta || d.Inputs[1].Mapping.Address != 92+delta || d.Inputs[2].Physical != 701+delta {
			t.Fatal(d)
		}
		m.Next.Address = 0
		d.Stripe.Logical = 0
		d.Inputs[1].Physical = 0
		d.Inputs[1].Mapping.Address = 0
		if p.Mapping.Next.Address != 70100 || p.Derivation.Stripe.Logical != 8300 || p.Derivation.Inputs[1].Physical != 92 || p.Derivation.Inputs[1].Mapping.Address != 92 {
			t.Fatal("changed caller evidence")
		}
	}
	p.State, p.Bytes, p.Derivation.Method = c.Missing, nil, "parity-unavailable"
	p.Derivation.Inputs[2].State = c.Unreadable
	gap, err := p.Subspan(c.Span{Offset: 91, Length: 2})
	if err != nil || gap.State != c.Missing || len(gap.Bytes) != 0 || gap.Derivation.Inputs[2].Physical != 735 {
		t.Fatal(gap, err)
	}
}

func TestSubspanDecoded(t *testing.T) {
	in := subspanProof().Extent
	in.Offset = 0
	sum := strings.Repeat("a", 64)
	d := &c.Decoding{Codec: "lz4", EncodedSize: 120, DecodedSize: 240, ActualSize: 240, OutputOffset: 36, InputSHA256: sum, OutputSHA256: sum, Inputs: []c.Extent{in}}
	p := Piece{Extent: c.Extent{Span: c.Span{Offset: 21, Length: 160}, State: c.Decoded, Decoding: d}, Bytes: make([]byte, 160)}
	for _, state := range []c.State{c.Decoded, c.Missing} {
		p.State = state
		if state == c.Missing {
			p.Bytes = nil
		}
		sub, e := p.Subspan(c.Span{Offset: 29, Length: 57})
		if e != nil || sub.State != state || state == c.Decoded && !Decoded(sub.Extent) || sub.Decoding.OutputOffset != 44 || d.OutputOffset != 36 {
			t.Fatal(sub, e)
		}
		v := sub.Decoding.Inputs[0]
		if v.Span != in.Span || v.Mapping.Address != 8300 || v.Derivation.Inputs[2].Physical != 701 {
			t.Fatal(v)
		}
		v.Derivation.Inputs[2].Physical = 0
		if in.Derivation.Inputs[2].Physical != 701 {
			t.Fatal("encoded input aliased")
		}
	}
}

func TestSubspanInvalid(t *testing.T) {
	p := subspanProof()
	for _, w := range []c.Span{{}, {Offset: -1, Length: 3}, {Offset: 56, Length: 1}, {Offset: 57, Length: 121}, {Offset: math.MaxInt64, Length: 1}} {
		if _, e := p.Subspan(w); !errors.Is(e, c.ErrRange) {
			t.Fatal(w, e)
		}
	}
	for i, change := range []func(*Piece){
		func(p *Piece) { p.Bytes = p.Bytes[:30] },
		func(p *Piece) { p.State = c.Missing },
		func(p *Piece) { p.Mapping.Next = p.Mapping },
		func(p *Piece) { p.Derivation.Inputs[1].Mapping.Logical = math.MaxInt64 },
		func(p *Piece) { p.Derivation.Stripe.Logical = math.MaxInt64 },
		func(p *Piece) { p.Derivation.Inputs[0].State = c.Data },
		func(p *Piece) { p.State, p.Bytes, p.SourceID, p.Physical = c.Missing, nil, "d", math.MaxInt64 },
		func(p *Piece) {
			p.State, p.Bytes = c.Unreadable, nil
			p.Derivation.Inputs[2].State = c.Unreadable
			p.Derivation.Inputs[2].Physical = math.MaxInt64
		},
		func(p *Piece) {
			p.State, p.Bytes, p.Decoding = c.Missing, nil, &c.Decoding{OutputOffset: math.MaxInt64}
		},
	} {
		sample := subspanProof()
		change(&sample)
		if _, err := sample.Subspan(c.Span{Offset: 58, Length: 1}); !errors.Is(err, c.ErrCorrupt) {
			t.Fatal(i, err)
		}
	}
}

func FuzzPieceSubspan(f *testing.F) {
	f.Add(uint64(math.MaxInt64-255), uint16(254), uint16(87), uint16(41), byte(1))
	f.Add(uint64(21), uint16(78), uint16(0), uint16(56), byte(2))
	f.Fuzz(func(t *testing.T, start uint64, size, lead, take uint16, which byte) {
		off := int64(start % math.MaxInt64)
		n := min(int64(size%4096)+1, math.MaxInt64-off)
		delta := int64(lead) % n
		length := int64(take)%(n-delta) + 1
		state := []c.State{c.Data, c.Missing, c.Unreadable, c.Zero, c.AssumedZero, c.Inferred}[which%6]
		p := Piece{Extent: c.Extent{Span: c.Span{Offset: off, Length: n}, State: state, Mapping: &c.Mapping{View: "pv", Kind: "k", Logical: off, Record: 41}}}
		if state == c.Data || state == c.Missing || state == c.Unreadable {
			p.SourceID = "drive"
			p.Physical = off
		}
		if state == c.Data || state == c.Zero || state == c.Inferred {
			p.Bytes = make([]byte, n)
			if state != c.Zero {
				for i := range p.Bytes {
					p.Bytes[i] = byte(i)
				}
			}
		}
		w := c.Span{Offset: off + delta, Length: length}
		got, err := p.Subspan(w)
		if err != nil || got.Span != w || got.State != state || got.Mapping.Logical != w.Offset || got.Mapping.Address != 0 || got.Mapping.Record != 41 || got.Mapping == p.Mapping {
			t.Fatal(got, err)
		}
		if p.SourceID == "" && got.Physical != 0 || p.SourceID != "" && got.Physical != w.Offset {
			t.Fatal(got)
		}
		if p.Bytes == nil && got.Bytes != nil || p.Bytes != nil && (!bytes.Equal(got.Bytes, p.Bytes[delta:delta+length]) || int64(cap(got.Bytes)) != length) {
			t.Fatal("size")
		}
	})
}
