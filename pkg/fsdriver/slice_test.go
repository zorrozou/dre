package fsdriver

import (
	"math"
	"testing"
)

func TestCropUnit(t *testing.T) {
	u := Unit{Codec: "zlib", DecodedSize: 20, MinDecoded: 17, ZeroTail: true, Skip: 1, Inputs: []EncodedRange{{Member: "a", Physical: 10, Length: 8}}, Align: 4}
	valid := func() Run {
		a := u
		a.Inputs = []EncodedRange{u.Inputs[0]}
		return Run{Span: Span{Offset: 2, Length: 16}, State: Decoded, Unit: &a}
	}
	keep := Span{Offset: 3, Length: 1}
	orig := valid()
	out, e := SliceRun(orig, keep)
	if e != nil || out.Unit.Skip != 2 || out.Unit.MinDecoded != 17 || out.Unit.DecodedSize != 20 {
		t.Fatal(out, e)
	}
	out.Unit.Inputs[0].Member = "b"
	if orig.Unit.Inputs[0].Member != "a" || orig.Unit.Skip != 1 {
		t.Fatal(orig)
	}
	for i, fn := range []func(r *Run){
		func(r *Run) { r.State = Data }, func(r *Run) { r.Unit = nil }, func(r *Run) { r.Member = "a" }, func(r *Run) { r.Unit.Skip = 2 }, func(r *Run) { r.Unit.Skip = -1 }, func(r *Run) { r.Unit.Codec = "" }, func(r *Run) { r.Unit.DecodedSize = 16 }, func(r *Run) { r.Unit.Inputs = nil }, func(r *Run) { r.Unit.Inputs[0].Physical = math.MaxInt64 }, func(r *Run) { r.Unit.Inputs[0].Length = 7 }, func(r *Run) { r.Unit.MinDecoded = 0 }, func(r *Run) { r.Unit.Align = 3 }, func(r *Run) { r.Unit.Align = 16 }, func(r *Run) { r.Unit.Inputs[0].Member = "" }, func(r *Run) { r.Physical = -1 },
	} {
		r := valid()
		fn(&r)
		if _, e := SliceRun(r, keep); e != ErrCorrupt {
			t.Fatal(i, e)
		}
	}
	for _, span := range []Span{{}, {Offset: 1, Length: 3}, {Offset: 17, Length: 2}, {Offset: 2, Length: math.MaxInt64}} {
		if _, e := SliceRun(orig, span); e != ErrRange {
			t.Fatal(e)
		}
	}
}
func TestCropPosition(t *testing.T) {
	s := Span{Offset: 10, Length: 18}
	for _, state := range []State{Data, Inferred, Zero, Missing, Unreadable} {
		r := Run{Span: s, State: state, Reason: "known"}
		if state == Data || state == Inferred {
			r.Physical = 63
			r.Member = "x"
		}
		a, e := SliceRun(r, Span{Offset: 19, Length: 9})
		if e != nil || a.State != state || a.Reason != "known" || a.Offset != 19 || a.Length != 9 || a.Member != r.Member {
			t.Fatal(a, e)
		}
		if r.Member != "" && a.Physical != 72 || r.Member == "" && a.Physical != 0 {
			t.Fatal(a)
		}
	}
	for _, r := range []Run{{Span: s, State: Rebuilt}, {Span: s, State: Data}, {Span: s, State: Zero}, {Span: s, State: Missing, Reason: "?", Physical: 10}, {Span: s, State: Unreadable, Member: "x", Reason: "?"}} {
		if _, e := SliceRun(r, s); e != ErrCorrupt {
			t.Fatal(e)
		}
	}
}
