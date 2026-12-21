package fsdriver

import (
	"context"
	"math"
	"math/rand/v2"
	"reflect"
	"strconv"
	"testing"
)

// The old drivers chose page boundaries by adding one complete object and
// checking a soft threshold before taking another. Compare every start,
// including starts that the normal 128-object request would skip.
func TestObjectListBoundaries(t *testing.T) {
	r := rand.New(rand.NewPCG(557, 899))
	list := ObjectList{Issues: []Finding{{Check: "part", Result: "absent", Reason: "missing tree"}}}
	for i := range 160 {
		n, m := 0, 1
		if i >= 130 {
			n, m = r.IntN(1100), r.IntN(1025)
		}
		switch i {
		case 130:
			n, m = 4095, 1
		case 131:
			n, m = 1, 1
		case 132:
			n, m = 5000, 0
		}
		list.Objects = append(list.Objects, Object{Key: Key{Object: strconv.Itoa(i)}, Runs: make([]Run, n), Links: make([]Link, m)})
	}
	for _, mode := range []BatchMode{ByReferences, ByRuns, ByObjects} {
		list.Mode = mode
		for start := 0; start <= len(list.Objects); start++ {
			for _, limit := range []int{1, 7, 63, 64, 127, 128, math.MaxInt} {
				// Compute boundaries independently of the scanner.
				capN := 64
				if mode == ByObjects {
					capN = 128
				}
				end := start + min(capN, limit, len(list.Objects)-start)
				sum := 0
				for i := start; i < end && mode != ByObjects; i++ {
					sum += len(list.Objects[i].Runs)
					if mode == ByReferences {
						sum += len(list.Objects[i].Links)
					}
					if sum >= 4096 {
						end = i + 1
						break
					}
				}
				b, e := list.Next(t.Context(), uint64(start), limit)
				if e != nil || b.Next != uint64(end) || b.Done != (end == len(list.Objects)) || len(b.Objects) != end-start || (len(b.Issues) != 0) != (start == 0) {
					t.Fatal(mode, start, end, limit, b.Next, e)
				}
				for j, x := range b.Objects {
					y := list.Objects[start+j]
					if x.Key != y.Key || len(x.Runs) != len(y.Runs) || len(x.Links) != len(y.Links) {
						t.Fatal(mode, start, j)
					}
				}
			}
		}
	}
}

func TestObjectListPrivateBatches(t *testing.T) {
	u := &Unit{Codec: "zlib", Inputs: []EncodedRange{{Member: "source", Physical: 12, Length: 14}}, DecodedSize: 64}
	runs := []Run{{Unit: u}, {Unit: u}}
	o := Object{Fragment: &Span{Length: 1}, Links: []Link{{Path: "old"}}, Runs: runs, Evidence: []Finding{{Check: "metadata"}}}
	list := ObjectList{Mode: ByObjects, Objects: []Object{o, o}, Issues: []Finding{{Check: "directory"}}}
	mutate := func(t *testing.T) {
		b, err := list.Next(t.Context(), 0, 2)
		if err != nil {
			t.Fatal(err)
		}
		x := &b.Objects[0]
		x.Fragment.Length++
		x.Links[0].Path = "edited"
		x.Runs[0].Physical++
		x.Runs[0].Unit.Codec = "changed"
		x.Runs[0].Unit.Inputs[0].Member = "new"
		x.Evidence[0].Check = "other"
		b.Issues[0].Check = "other"
		y := b.Objects[1]
		if x.Runs[1].Unit.Codec != "zlib" || x.Runs[1].Unit.Inputs[0].Member != "source" || y.Fragment.Length != 1 || y.Links[0].Path != "old" || y.Runs[0].Physical != 0 || y.Evidence[0].Check != "metadata" || list.Issues[0].Check != "directory" || !reflect.DeepEqual(y, o) {
			t.Fatal("shared result")
		}
	}
	for range 8 {
		t.Run("read", func(t *testing.T) { t.Parallel(); mutate(t) })
	}
}

type cancelListContext struct {
	context.Context
	calls int
}

func (c *cancelListContext) Err() error {
	c.calls++
	if c.calls >= 4 {
		return context.Canceled
	}
	return nil
}

func TestObjectListInvalid(t *testing.T) {
	z := ObjectList{}
	ctx := t.Context()
	empty, e := z.Next(ctx, 0, 1)
	if e != nil || !empty.Done || empty.Next != 0 || empty.Objects != nil {
		t.Fatal(empty, e)
	}
	bad := func(l ObjectList, c context.Context, k uint64, n int, want error) {
		t.Helper()
		b, e := l.Next(c, k, n)
		if e != want || !reflect.DeepEqual(b, Batch{}) {
			t.Fatalf("%v expected %v, next=%d", e, want, b.Next)
		}
	}
	bad(z, nil, 0, 1, ErrRange)
	bad(z, ctx, 0, 0, ErrRange)
	bad(z, ctx, math.MaxUint64, 1, ErrRange)
	bad(ObjectList{Mode: 255}, ctx, 0, 1, ErrRange)
	bad(ObjectList{Issues: make([]Finding, 129)}, ctx, 0, 1, ErrBudget)
	cancelled, stop := context.WithCancel(ctx)
	stop()
	bad(z, cancelled, 0, 1, context.Canceled)
	mid := ObjectList{Objects: []Object{{}, {Runs: make([]Run, 5000)}}}
	bad(mid, &cancelListContext{Context: ctx}, 0, 2, context.Canceled)
	shared := &Unit{Inputs: make([]EncodedRange, 256)}
	runs := make([]Run, 2048)
	for i := range runs {
		runs[i].Unit = shared
	}
	for _, o := range []Object{
		{Evidence: make([]Finding, 257)}, {Links: make([]Link, 1025)}, {Runs: make([]Run, 32769)},
		{Runs: []Run{{Unit: &Unit{Inputs: make([]EncodedRange, 257)}}}}, {Runs: runs},
	} {
		l := ObjectList{Objects: []Object{{}, o}, Issues: []Finding{{Check: "first"}}}
		// Do not eagerly inspect or copy a later page.
		b, e := l.Next(ctx, 0, 1)
		if e != nil || b.Next != 1 || b.Done || len(b.Issues) != 1 {
			t.Fatal(b, e)
		}
		bad(l, ctx, 0, 2, ErrBudget)
		bad(l, ctx, 1, 1, ErrBudget)
	}
}
