package fsdriver_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type shortReader struct {
	*bytes.Reader
	reads int
	limit int64
}

func (s *shortReader) ReadAt(dst []byte, start int64) (int, error) {
	if start < 0 || int64(len(dst)) > s.limit-start {
		panic("read beyond prefix")
	}
	s.reads++
	return s.Reader.ReadAt(dst, start)
}

func TestTruncated(t *testing.T) {
	r := &shortReader{Reader: bytes.NewReader([]byte("abcdefghij")), limit: 10}
	ctx := t.Context()
	source, e := f.ReaderView("disk", "v", r, 10, []f.Span{{Offset: 1, Length: 1}})
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("v", "1", []f.Member{{ID: "disk", Role: "data", Version: "v", Size: 10, View: source}})
	if e != nil {
		t.Fatal(e)
	}
	tail, e := v.Truncated(ctx, "short", "disk", math.MaxInt64)
	if e != nil {
		t.Fatal(e)
	}
	orig, _ := v.Single()
	if orig.Size != 10 || orig.View != source || tail.Member().Size != math.MaxInt64 || tail.Member().ID != "disk" || r.reads != 0 {
		t.Fatal("changed source or read it")
	}
	// Projection must not read the file or charge the caller for a missing suffix.
	in := []f.Run{
		{Span: f.Span{Length: 4}, Member: "disk", State: f.Data, Physical: 8, Reason: "extent"},
		{Span: f.Span{Offset: 4, Length: 2}, State: f.Zero, Reason: "hole"},
		{Span: f.Span{Offset: 6, Length: 3}, Member: "disk", State: f.Data, Physical: 0},
		{Span: f.Span{Offset: 9, Length: 2}, State: f.Unreadable, Reason: "source failed"},
		{Span: f.Span{Offset: 11, Length: 1}, State: f.Data, Physical: math.MaxInt64 - 1, Member: "disk"},
	}
	out, e := tail.Translate(ctx, in)
	if e != nil || r.reads != 0 || len(out) != 6 || out[0].Length != 2 || out[1].State != f.Missing || out[1].Reason != "extent, truncated member suffix" || out[2] != in[1] || out[3] != in[2] || out[4] != in[3] || out[5].State != f.Missing {
		t.Fatal(out, e)
	}
	obj, e := v.Map("original", 12, out)
	if e != nil {
		t.Fatal(e)
	}
	var got []byte
	e = obj.Read(ctx, f.Span{Length: 12}, func(p f.Piece) error {
		if p.Offset != int64(len(got)) {
			t.Fatal(p)
		}
		switch p.State {
		case f.Missing, f.Unreadable:
			if len(p.Bytes) != 0 {
				t.Fatal(p)
			}
			got = append(got, bytes.Repeat([]byte{'?'}, int(p.Length))...)
		default:
			got = append(got, p.Bytes...)
		}
		return nil
	})
	if e != nil || string(got) != "ij??\x00\x00a?c???" {
		t.Fatal(got, e)
	}
	// A distinct declared length yields a distinct view version.
	again, e := v.Truncated(ctx, "short", "disk", 11)
	if e != nil || again.Member().Version == tail.Member().Version {
		t.Fatal(e)
	}
	_, ok, e := f.Exact(ctx, tail.Member().View, math.MaxInt64-1, 1)
	if e != nil || ok {
		t.Fatal(e, ok)
	}
}

func TestTruncatedRejections(t *testing.T) {
	ctx := t.Context()
	v := replayVolume(t, []byte("abcd"), []byte("xy"), nil)
	c, cancel := context.WithCancel(ctx)
	cancel()
	for _, member := range []string{"absent", "unknown", ""} {
		if x, e := v.Truncated(ctx, "short", member, 20); x != nil || e == nil {
			t.Fatal(member, e)
		}
	}
	for _, n := range []int64{-1, 0, 3, 4} {
		if x, e := v.Truncated(ctx, "short", "data", n); x != nil || e == nil {
			t.Fatal(n, e)
		}
	}
	if _, e := v.Truncated(c, "short", "data", 20); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := v.Truncated(ctx, "", "data", 20); e == nil {
		t.Fatal("empty ID")
	}
	short, e := v.Truncated(ctx, "short", "data", 20)
	if e != nil {
		t.Fatal(e)
	}
	if a, e := short.Translate(c, nil); a != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(a, e)
	}
	if a, e := short.Translate(ctx, nil); len(a) != 0 || e != nil {
		t.Fatal(a, e)
	}
	for _, row := range []f.Run{
		{Span: f.Span{Length: 1}, Member: "journal", State: f.Data},
		{Span: f.Span{Length: 1}, Member: "data", State: f.Data, Physical: 20},
		{Span: f.Span{Length: 1}, Member: "data", State: f.Data, Physical: math.MaxInt64},
		{Span: f.Span{Length: 2}, Member: "data", State: f.Data, Physical: -1},
		{Span: f.Span{Offset: 1, Length: 1}, Member: "data", State: f.Data},
		{Span: f.Span{Length: 5}, Member: "data", State: f.Data, Reason: strings.Repeat("a", 2048)},
		{Span: f.Span{Length: 1}, Member: "data", State: f.Data, Unit: &f.Unit{}},
		{Span: f.Span{Length: 1}, State: f.Zero},
		{Span: f.Span{Length: 1}, State: f.AssumedZero, Reason: "unproved"},
		{Span: f.Span{Length: 1}, State: f.Decoded},
		{Span: f.Span{Length: 1}, Member: "data", State: f.Inferred},
	} {
		if a, e := short.Translate(ctx, []f.Run{row}); a != nil || e == nil {
			t.Fatal(row, a, e)
		}
	}
	seq := make([]f.Run, 16385)
	for i := range seq {
		seq[i] = f.Run{Span: f.Span{Offset: int64(3 * i), Length: 3}, Member: "data", Physical: 3, State: f.Data}
	}
	if a, e := short.Translate(ctx, seq); a != nil || !errors.Is(e, f.ErrBudget) {
		t.Fatal(len(a), e)
	}
	if a, e := short.Translate(ctx, seq[:16384]); len(a) != 32768 || e != nil {
		t.Fatal(len(a), e)
	}
}

func FuzzTruncated(fz *testing.F) {
	fz.Add([]byte{1, 3, 2, 5, 1, 7, 3})
	fz.Add([]byte{6, 9, 8, 1, 4, 4})
	fz.Fuzz(func(t *testing.T, seed []byte) {
		if len(seed) < 4 || len(seed) > 64 {
			return
		}
		n := int64(seed[0]%32 + 1)
		full := n + int64(seed[1]%32+1)
		v := replayVolume(t, make([]byte, n), []byte{7}, nil)
		m, e := v.Truncated(t.Context(), "short", "data", full)
		if e != nil {
			t.Fatal(e)
		}
		var runs []f.Run
		var want, got []int64
		for i := 2; i+1 < len(seed); i += 2 {
			pos := int64(seed[i]) % full
			size := int64(seed[i+1])%(full-pos) + 1
			runs = append(runs, f.Run{Span: f.Span{Offset: int64(len(want)), Length: size}, State: f.Data, Physical: pos, Member: "data"})
			for x := pos; x < pos+size; x++ {
				want = append(want, min(x, n))
			}
		}
		out, e := m.Translate(t.Context(), runs)
		if e != nil {
			t.Fatal(e)
		}
		for _, r := range out {
			if r.Offset != int64(len(got)) || r.Length <= 0 {
				t.Fatal(r)
			}
			for i := int64(0); i < r.Length; i++ {
				switch r.State {
				case f.Missing:
					if r.Member != "" || r.Physical != 0 || r.Reason == "" {
						t.Fatal(r)
					}
					got = append(got, n)
				case f.Data:
					if r.Member != "data" || r.Physical+i >= n {
						t.Fatal(r)
					}
					got = append(got, r.Physical+i)
				default:
					t.Fatal(r)
				}
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatal(out, want)
		}
	})
}
