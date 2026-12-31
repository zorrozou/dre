package xfs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func modelLogicalRun(i int, k byte) f.Run {
	r := f.Run{Span: f.Span{Offset: int64(i) * 512, Length: 512}, State: f.Zero, Reason: "sparse range"}
	switch k % 6 {
	case 1:
		r.Reason = "unwritten extent"
	case 2:
		r.State = f.Data
		r.Physical = 32768 + int64(i)*1024
		r.Member = "data"
		r.Reason = ""
	case 3:
		r.State = f.Missing
		r.Reason = "unavailable"
	case 4:
		r.State = f.Zero
		r.Reason = "another reason"
	case 5:
		r.State = f.Missing
		r.Reason = "disputed"
	}
	return r
}

func TestXFSLogicalRunsThreshold(t *testing.T) {
	ctx := t.Context()
	var out logicalRuns
	var want []f.Run
	for i := 0; i < maxFileRuns; i++ {
		r := modelLogicalRun(i, byte(i%2))
		want = append(want, r)
		if e := out.add(ctx, r, true); e != nil {
			t.Fatal(e)
		}
	}
	if out.compact || !slices.Equal(out.finish(), want) {
		t.Fatal("premature fold")
	}
	r := modelLogicalRun(maxFileRuns, 2)
	if e := out.add(ctx, r, false); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	if !slices.Equal(out.finish(), want) {
		t.Fatal("failed add")
	}
	run, cancel := context.WithCancel(ctx)
	copyOf := logicalRuns{runs: slices.Clone(want)}
	cancel()
	if e := copyOf.add(run, r, true); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := out.add(ctx, r, true); e != nil {
		t.Fatal(e)
	}
	got := out.finish()
	if len(got) != 2 || got[1] != r || got[0].Length != maxFileRuns*512 || got[0].State != f.Zero || got[0].Reason != "logical zeroes from 8388608 sparse bytes, 8388608 unwritten bytes" {
		t.Fatal(len(got), got[:min(len(got), 2)])
	}
	fmt.Println("FC07a.12 threshold", len(want), len(got))
}

func TestXFSLogicalRunsLimits(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []byte{2, 3, 4, 5} {
		var b logicalRuns
		for i := 0; i < maxFileRuns; i++ {
			if e := b.add(ctx, modelLogicalRun(i, kind), true); e != nil {
				t.Fatal(e)
			}
		}
		if e := b.add(ctx, modelLogicalRun(maxFileRuns, 0), true); !errors.Is(e, f.ErrBudget) {
			t.Fatal(kind, e)
		}
	}
	var b logicalRuns
	for i := 0; i < maxFileRuns; i++ {
		k := byte(2)
		if i >= maxFileRuns-2 {
			k = 1
		}
		if e := b.add(ctx, modelLogicalRun(i, k), true); e != nil {
			t.Fatal(e)
		}
	}
	if e := b.add(ctx, modelLogicalRun(maxFileRuns, 5), true); e != nil {
		t.Fatal(e)
	}
	if e := b.add(ctx, modelLogicalRun(maxFileRuns+1, 4), true); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	if g := b.finish(); len(g) != maxFileRuns || g[maxFileRuns-2].Length != 1024 || g[maxFileRuns-2].Reason != "unwritten extent" || g[maxFileRuns-1].State != f.Missing {
		t.Fatal(len(g))
	}
	fmt.Println("FC07a.12 refused", 5)
}

// Check directly against the original per-sector logical attributes.
// Data and missing ranges must not move or be combined. No disclosure
// of physical source bytes is implied by a logical zero.
func checkLogicalRuns(t *testing.T, b []byte) {
	t.Helper()
	ctx := t.Context()
	x := logicalRuns{compact: true}
	for i, k := range b {
		if e := x.add(ctx, modelLogicalRun(i, k), true); e != nil {
			t.Fatal(e)
		}
	}
	got := x.finish()
	i := 0
	for _, r := range got {
		if !r.Span.Valid() || r.Offset != int64(i)*512 || r.Length%512 != 0 || r.End() > int64(len(b))*512 {
			t.Fatal("boundary")
		}
		first := i
		sparse := int64(0)
		for ; int64(i)*512 < r.End(); i++ {
			input := modelLogicalRun(i, b[i])
			if b[i]%6 >= 2 {
				if input != r {
					t.Fatal("changed nonmergeable run", i, input, r)
				}
			} else {
				if r.State != f.Zero || r.Physical != 0 || r.Member != "" || r.Unit != nil {
					t.Fatal(i, r)
				}
				if b[i]%6 == 0 {
					sparse += 512
				}
			}
		}
		if i-first > 1 {
			reason := "unwritten extent"
			if r.Length == sparse {
				reason = "sparse range"
			} else if sparse != 0 {
				reason = fmt.Sprintf("logical zeroes from %d sparse bytes, %d unwritten bytes", sparse, r.Length-sparse)
			}
			if r.Reason != reason {
				t.Fatal(reason, r.Reason)
			}
		}
	}
	if i != len(b) {
		t.Fatal(i, len(b))
	}
}

func TestXFSLogicalRunsBoundaries(t *testing.T) {
	for i := range 7776 {
		b := [5]byte{}
		for j := range b {
			b[j] = byte(i % 6)
			i /= 6
		}
		checkLogicalRuns(t, b[:])
	}
	fmt.Println("FC07a.12 patterns", 7776)
}

func FuzzXFSLargeLogicalRuns(fz *testing.F) {
	fz.Add([]byte{0, 0, 1, 2, 3, 4, 5, 0})
	fz.Add([]byte{1, 0, 1, 5})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) <= 1024 {
			checkLogicalRuns(t, b)
		}
	})
}
