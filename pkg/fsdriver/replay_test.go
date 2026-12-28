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

func replayVolume(t *testing.T, a, b []byte, gaps []f.Span) f.Volume {
	t.Helper()
	member := func(id string, data []byte, gaps []f.Span) f.Member {
		v, e := f.ReaderView(id, "v", bytes.NewReader(data), int64(len(data)), gaps)
		if e != nil {
			t.Fatal(e)
		}
		return f.Member{ID: id, Version: "v", Role: "data", View: v, Size: int64(len(data))}
	}
	v, e := f.NewVolume("abc", "v", []f.Member{member("data", a, nil), member("journal", b, gaps), {ID: "absent", Version: "v", Role: "missing", Size: 8}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func rewrite(at, n, pos int64) f.Run {
	return f.Run{Span: f.Span{Offset: at, Length: n}, Member: "journal", Physical: pos, State: f.Data, Reason: "committed"}
}

func TestReplayView(t *testing.T) {
	ctx := t.Context()
	base := []byte("abcdefg")
	v := replayVolume(t, base, []byte("WXYZ"), []f.Span{{Offset: 1, Length: 1}})
	writes := []f.Run{rewrite(4, 2, 2), rewrite(1, 2, 0)}
	m, e := v.Replay(ctx, "log", "data", writes)
	if e != nil {
		t.Fatal(e)
	}
	m2, e := v.Replay(ctx, "log", "data", []f.Run{writes[1], writes[0]})
	if e != nil || m2.Member().Version != m.Member().Version {
		t.Fatal(e)
	}
	if writes[0].Offset != 4 {
		t.Fatal("reordered input")
	}
	clear(writes)
	file := f.Run{Span: f.Span{Length: 6}, Physical: 1, Member: "data", State: f.Data, Reason: "extent"}
	out, e := m.Translate(ctx, []f.Run{file})
	if e != nil || len(out) != 4 || out[0].Reason != "extent, committed" || out[2].Member != "journal" {
		t.Fatal(out, e)
	}
	exported, e := v.Map("file", 6, out)
	if e != nil {
		t.Fatal(e)
	}
	for _, which := range []struct {
		view f.View
		at   int64
	}{{m.Member().View, 1}, {exported, 0}} {
		for i, c := range []byte("W?dYZg") {
			b, ok, e := f.Exact(ctx, which.view, which.at+int64(i), 1)
			if e != nil || ok != (i != 1) || ok && b[0] != c {
				t.Fatal(i, b, ok, e)
			}
		}
	}
	if string(base) != "abcdefg" {
		t.Fatal("changed base")
	}
	zero := f.Run{Span: f.Span{Length: 5}, State: f.Zero, Reason: "sparse"}
	miss := f.Run{Span: f.Span{Offset: 5, Length: 1}, State: f.Missing, Reason: "lost"}
	if got, e := m.Translate(ctx, []f.Run{zero, miss}); e != nil || !slices.Equal(got, []f.Run{zero, miss}) {
		t.Fatal(got, e)
	}
	for _, pair := range [][]f.Run{{rewrite(-1, 2, 1)}, {rewrite(0, 0, 1)}, {rewrite(2, 3, 0), rewrite(4, 1, 0)}, {rewrite(6, 2, 0)}, {rewrite(1, 3, 2)}, {rewrite(1, 2, math.MaxInt64)}, {zero}, {{Span: f.Span{Length: 1}, State: f.Data, Member: "absent", Reason: "lost"}}, {{Span: f.Span{Length: 1}, State: f.Data, Member: "data"}}} {
		if got, e := v.Replay(ctx, "log", "data", pair); e == nil || got != nil {
			t.Fatal(pair, got, e)
		}
	}
	for _, a := range []f.Run{miss, rewrite(0, 2, 1), {Span: f.Span{Length: 2}, State: f.Data, Physical: 6, Member: "data"}, {Span: f.Span{Length: 3}, State: f.Inferred, Member: "data"}, {Span: f.Span{Length: 2}, State: f.Data, Member: "data", Reason: strings.Repeat("a", 2048)}} {
		if got, e := m.Translate(ctx, []f.Run{a}); e == nil || got != nil {
			t.Fatal(a, got, e)
		}
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := v.Replay(stop, "log", "data", nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := m.Translate(stop, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := v.Replay(ctx, "log", "data", make([]f.Run, 65537)); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	if _, e := m.Translate(ctx, make([]f.Run, 32769)); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}
func FuzzReplayView(fz *testing.F) {
	fz.Add([]byte{4, 8, 31, 32, 1, 0, 0, 0}, byte(4), byte(9))
	fz.Add([]byte{}, byte(0), byte(0))
	fz.Fuzz(func(t *testing.T, ops []byte, start, size byte) {
		a := make([]byte, 64)
		b := make([]byte, 64)
		for i := range a {
			a[i] = byte(i)
			b[i] = byte(i + 64)
		}
		v := replayVolume(t, a, b, nil)
		oracle := bytes.Clone(a)
		var writes []f.Run
		for i, op := range ops {
			if i >= 16 {
				break
			}
			n := 1 + int(op)%4
			j := int(op>>2) % (65 - n)
			w := rewrite(int64(i*4), int64(n), int64(j))
			ref := b
			if op&16 != 0 {
				w.Member = "data"
				ref = a
			}
			writes = append(writes, w)
			copy(oracle[i*4:], ref[j:j+n])
		}
		slices.Reverse(writes)
		r, e := v.Replay(t.Context(), "log", "data", writes)
		if e != nil {
			t.Fatal(e)
		}
		off := int64(start % 64)
		n := 1 + int64(size)%(64-off)
		parts, e := r.Translate(t.Context(), []f.Run{{Span: f.Span{Length: n}, Physical: off, Member: "data", State: f.Data}})
		if e != nil {
			t.Fatal(e)
		}
		file, e := v.Map("file", n, parts)
		if e != nil {
			t.Fatal(e)
		}
		for _, test := range []struct {
			view   f.View
			offset int64
		}{{r.Member().View, off}, {file, 0}} {
			got, ok, e := f.Exact(t.Context(), test.view, test.offset, n)
			if e != nil || !ok || !bytes.Equal(got, oracle[off:off+n]) {
				t.Fatal(got, ok, e)
			}
		}
	})
}
