package fsdriver

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
)

var forkKey = Key{Volume: "fs", Tree: "tree", Snapshot: "snap", Object: "7", Generation: "3", Stream: "fork"}

func validPart(_ context.Context, r PartRef) (Part, error) {
	return Part{Owner: forkKey, Ref: r, Runs: []Run{{Span: r.Span, State: Data, Member: "m", Physical: r.Span.Offset + 64}}}, nil
}

func TestJoinParts(t *testing.T) {
	whole := Span{Offset: 5, Length: 12}
	inputs := []PartRef{{"a", Span{Offset: 6, Length: 2}}, {"c", Span{Offset: 11, Length: 4}}, {"b", Span{Offset: 9, Length: 2}}}
	orig := slices.Clone(inputs)
	var order string
	out, e := JoinParts(t.Context(), forkKey, whole, inputs, func(ctx context.Context, r PartRef) (Part, error) {
		order += r.Source
		if r.Source == "b" {
			return Part{}, ErrGap
		}
		return validPart(ctx, r)
	})
	if e != nil || order != "abc" || !slices.Equal(inputs, orig) || len(out) != 6 {
		t.Fatal(out, e)
	}
	for i, off := range []int64{5, 6, 8, 9, 11, 15} {
		if out[i].Offset != off || ((i == 1 || i == 4) != (out[i].State == Data)) {
			t.Fatal(out)
		}
	}
	empty, e := JoinParts(t.Context(), forkKey, whole, nil, validPart)
	if e != nil || len(empty) != 1 || empty[0].State != Missing || empty[0].Span != whole {
		t.Fatal(empty, e)
	}
	for _, bad := range [][]PartRef{
		{inputs[0], inputs[0]}, {{"a", Span{Offset: 5, Length: 6}}, inputs[2]},
		{{"a", Span{Offset: 5, Length: 1}}, inputs[0]}, {{"x", Span{Length: 5}}},
		{{"", whole}}, {{"x", Span{Offset: math.MaxInt64, Length: 8}}},
		make([]PartRef, 32769),
	} {
		_, e = JoinParts(t.Context(), forkKey, whole, bad, func(_ context.Context, _ PartRef) (Part, error) { t.Fatal("premature read"); return Part{}, nil })
		if e == nil {
			t.Fatal(len(bad))
		}
	}
	for i, change := range []func(*Part){
		func(p *Part) { p.Owner.Generation = "4" }, func(p *Part) { p.Owner.Snapshot = "later" },
		func(p *Part) { p.Owner.Stream = "" }, func(p *Part) { p.Owner.Object = "18" },
		func(p *Part) { p.Owner.StorageVersion = "changed" }, func(p *Part) { p.Owner.Tree = "other" },
		func(p *Part) { p.Owner.Volume = "other" }, func(p *Part) { p.Ref.Source = "different" },
		func(p *Part) { p.Ref.Span.Offset++ }, func(p *Part) { p.Runs[0].Length-- },
		func(p *Part) { p.Runs[0].Physical = math.MaxInt64 }, func(p *Part) { p.Runs[0].Offset-- },
		func(p *Part) { p.Runs[0].State = Zero }, func(p *Part) { p.Runs[0].Unit = &Unit{} },
		func(p *Part) { p.Runs = nil }, func(p *Part) { p.Runs = append(p.Runs, p.Runs[0]) },
	} {
		result, e := JoinParts(t.Context(), forkKey, whole, inputs, func(ctx context.Context, r PartRef) (Part, error) {
			p, _ := validPart(ctx, r)
			if r.Source == "c" {
				change(&p)
			}
			return p, nil
		})
		if !errors.Is(e, ErrCorrupt) || result != nil {
			t.Fatal(i, e, result)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, e = JoinParts(ctx, forkKey, whole, inputs, func(context.Context, PartRef) (Part, error) { cancel(); return Part{}, ErrGap }); e != context.Canceled {
		t.Fatal(e)
	}
	if _, e = JoinParts(t.Context(), forkKey, whole, inputs, func(context.Context, PartRef) (Part, error) { return Part{}, errors.Join(ErrGap, ErrBudget) }); !errors.Is(e, ErrBudget) {
		t.Fatal(e)
	}
}

func TestJoinDetach(t *testing.T) {
	unit := &Unit{Codec: "zlib", DecodedSize: 5, Inputs: []EncodedRange{{Member: "m", Physical: 11, Length: 4}}}
	refs := []PartRef{{"1", Span{Length: 5}}, {"2", Span{Offset: 5, Length: 5}}}
	out, e := JoinParts(t.Context(), forkKey, Span{Length: 10}, refs, func(ctx context.Context, r PartRef) (Part, error) {
		p, _ := validPart(ctx, r)
		unit.Inputs[0].Physical += 4
		p.Runs[0] = Run{Span: r.Span, Unit: unit, State: Decoded}
		return p, nil
	})
	unit.Inputs[0].Physical = 0
	if e != nil || out[0].Unit.Inputs[0].Physical != 15 || out[1].Unit.Inputs[0].Physical != 19 {
		t.Fatal(out, e)
	}
}

func FuzzJoinParts(fz *testing.F) {
	fz.Add([]byte{0, 0, 1, 2, 2, 0, 5, 3, 1})
	fz.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 300 {
			return
		}
		var refs []PartRef
		var cells [32]byte
		valid := true
		for pos := 0; pos+3 <= len(raw); pos += 3 {
			id := fmt.Sprint(pos)
			first := int(raw[pos+1] % 32)
			size := int(raw[pos+2]%8) + 1
			refs = append(refs, PartRef{id, Span{Offset: int64(first), Length: int64(size)}})
			for j := first; j < first+size; j++ {
				if j >= 32 || cells[j] != 0 {
					valid = false
					break
				}
				cells[j] = raw[pos]%3 + 1
			}
		}
		load := func(ctx context.Context, r PartRef) (Part, error) {
			i := r.Span.Offset
			if cells[i] == 1 {
				return Part{}, ErrGap
			}
			p, _ := validPart(ctx, r)
			if cells[i] == 2 {
				p.Runs[0] = Run{Span: r.Span, State: Zero, Reason: "sparse"}
			}
			return p, nil
		}
		first, e := JoinParts(t.Context(), forkKey, Span{Length: 32}, refs, load)
		if !valid {
			if e == nil || first != nil {
				t.Fatal(first, e)
			}
			return
		}
		slices.Reverse(refs)
		second, e2 := JoinParts(t.Context(), forkKey, Span{Length: 32}, refs, load)
		if e != nil || e2 != nil || !reflect.DeepEqual(first, second) {
			t.Fatal(first, second, e, e2)
		}
		var pos int64
		for _, part := range first {
			if pos != part.Offset || !part.Span.Valid() {
				t.Fatal(part)
			}
			for ; pos < part.End(); pos++ {
				if part.State != []State{Missing, Missing, Zero, Data}[cells[pos]] {
					t.Fatal(raw, part, cells)
				}
			}
		}
		if pos != 32 {
			t.Fatal(first)
		}
	})
}
