package fsdriver_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func replayGap(at, n int64) f.Run {
	return f.Run{Span: f.Span{Offset: at, Length: n}, State: f.Missing, Reason: "unresolved later write"}
}

func TestReplayWithGaps(t *testing.T) {
	ctx := t.Context()
	base := []byte("0123456789")
	v := replayVolume(t, base, []byte("ABCD"), nil)
	gap := replayGap(3, 2)
	w := rewrite(5, 3, 1)
	changes := []f.Run{w, gap}
	r, e := v.ReplayWithGaps(ctx, "point", "data", changes)
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Equal(changes, []f.Run{w, gap}) {
		t.Fatal("changed argument")
	}
	clear(changes)
	other, e := v.ReplayWithGaps(ctx, "point", "data", []f.Run{gap, w})
	if e != nil || other.Member().Version != r.Member().Version {
		t.Fatal("unstable view", e)
	}
	for _, rows := range [][]f.Run{{w}, {replayGap(4, 1), w}} {
		diff, e := v.ReplayWithGaps(ctx, "point", "data", rows)
		if e != nil || diff.Member().Version == r.Member().Version {
			t.Fatal("ambiguous view", rows, e)
		}
	}
	in := []f.Run{{Span: f.Span{Length: 7}, State: f.Data, Member: "data", Physical: 2, Reason: "body"}}
	got, e := r.Translate(ctx, in)
	if e != nil || len(got) != 4 || got[1].Offset != 1 || got[1].Length != 2 || got[1].State != f.Missing || got[1].Member != "" || got[1].Physical != 0 || got[1].Reason != "body, "+gap.Reason || got[2].Reason != "body, "+w.Reason {
		t.Fatal(got, e)
	}
	file, e := v.Map("file", 7, got)
	if e != nil {
		t.Fatal(e)
	}
	for i, b := range []byte("2??BCD8") {
		for _, p := range []struct {
			v  f.View
			at int64
		}{{file, int64(i)}, {r.Member().View, int64(i) + 2}} {
			x, ok, e := f.Exact(ctx, p.v, p.at, 1)
			if e != nil || ok != (b != '?') || ok && x[0] != b {
				t.Fatal(i, x, ok, e)
			}
		}
	}
	if b, ok, e := f.Exact(ctx, r.Member().View, 0, 10); e != nil || ok || b != nil {
		t.Fatal("whole read across gap", b, ok, e)
	}
	if !bytes.Equal(base, []byte("0123456789")) {
		t.Fatal("base changed")
	}
	if view, e := v.Replay(ctx, "strict", "data", []f.Run{gap}); e == nil || view != nil {
		t.Fatal("strict replay accepted a gap")
	}
	for _, bad := range [][]f.Run{
		{w, replayGap(4, 2)}, {gap, gap}, {replayGap(-1, 1)}, {replayGap(2, 0)}, {replayGap(9, 2)}, {replayGap(1, math.MaxInt64)},
		{{Span: gap.Span, State: f.Zero, Reason: "manufactured"}}, {{Span: gap.Span, State: f.Inferred, Reason: "guess"}},
		{{Span: gap.Span, State: f.Missing, Reason: "stale", Physical: 4}}, {{Span: gap.Span, State: f.Missing, Reason: "stale", Member: "data"}},
		{{Span: gap.Span, State: f.Missing}}, {{Span: gap.Span, State: f.Missing, Reason: strings.Repeat("x", 1025)}},
		{{Span: gap.Span, State: f.Missing, Reason: "stale", Unit: &f.Unit{}}},
	} {
		if view, e := v.ReplayWithGaps(ctx, "point", "data", bad); e == nil || view != nil {
			t.Fatal(bad, view, e)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := v.ReplayWithGaps(cancelled, "point", "data", nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := v.ReplayWithGaps(ctx, "point", "data", make([]f.Run, 65537)); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}

// Compare both views with an independent byte oracle. Home, journal,
// unknown and unchanged bytes may be adjacent at any file boundary.
func FuzzReplayWithGaps(fz *testing.F) {
	fz.Add([]byte{0, 255, 16, 3, 48, 34, 4, 60}, byte(2), byte(26))
	fz.Add([]byte{32, 33, 34, 35, 36}, byte(0), byte(63))
	fz.Add([]byte{}, byte(63), byte(0))
	fz.Fuzz(func(t *testing.T, ops []byte, start, size byte) {
		a, b := make([]byte, 64), make([]byte, 64)
		for i := range a {
			a[i], b[i] = byte(i+1), byte(i+65)
		}
		v := replayVolume(t, a, b, nil)
		want := bytes.Clone(a)
		var rows []f.Run
		for i, op := range ops {
			if i >= 16 {
				break
			}
			n := 1 + int(op)%4
			pos := int(op>>2) % (65 - n)
			at := 4 * i
			var row f.Run
			if op&32 != 0 {
				row = replayGap(int64(at), int64(n))
				clear(want[at : at+n])
			} else {
				row = rewrite(int64(at), int64(n), int64(pos))
				src := b
				if op&16 != 0 {
					row.Member = "data"
					src = a
				}
				copy(want[at:], src[pos:pos+n])
			}
			rows = append(rows, row)
		}
		ctx := t.Context()
		slices.Reverse(rows)
		r, e := v.ReplayWithGaps(ctx, "point", "data", rows)
		if e != nil {
			t.Fatal(e)
		}
		off := int64(start % 64)
		n := 1 + int64(size)%(64-off)
		parts, e := r.Translate(ctx, []f.Run{{Span: f.Span{Length: n}, Physical: off, Member: "data", State: f.Data}})
		if e != nil {
			t.Fatal(e)
		}
		file, e := v.Map("file", n, parts)
		if e != nil {
			t.Fatal(e)
		}
		for _, p := range []struct {
			v  f.View
			at int64
		}{{file, 0}, {r.Member().View, off}} {
			for i, ch := range want[off : off+n] {
				got, ok, e := f.Exact(ctx, p.v, p.at+int64(i), 1)
				if e != nil || ok != (ch != 0) || ok && got[0] != ch {
					t.Fatal(rows, i, ch, ok, got, e)
				}
			}
		}
	})
}
