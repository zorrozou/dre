package parts_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A driver's verified index says where the next three records belong.
// Each lookup separately validates the referenced record and its owner.
// A missing middle section must not shift the last run towards the start.
func TestContinuation(t *testing.T) {
	owner := f.Key{Volume: "V", Object: "7", Generation: "2", Stream: "resource"}
	one := f.PartRef{Source: "leaf-25:1", Span: f.Span{Length: 3}}
	two := f.PartRef{Source: "leaf-39:4", Span: f.Span{Offset: 3, Length: 2}}
	three := f.PartRef{Source: "leaf-91:0", Span: f.Span{Offset: 5, Length: 4}}
	refs := []f.PartRef{three, one, two}
	records := map[string]f.Part{
		one.Source:   {Owner: owner, Ref: one, Runs: []f.Run{{Span: one.Span, Member: "data", Physical: 4, State: f.Data}}},
		three.Source: {Owner: owner, Ref: three, Runs: []f.Run{{Span: three.Span, Member: "data", State: f.Data}}},
	}
	read := func(ctx context.Context, ref f.PartRef) (f.Part, error) {
		if err := ctx.Err(); err != nil {
			return f.Part{}, err
		}
		part, ok := records[ref.Source]
		if !ok {
			return f.Part{}, f.ErrGap
		}
		return part, nil
	}
	full := f.Span{Length: 9}
	runs, e := f.JoinParts(t.Context(), owner, full, refs, read)
	if e != nil || len(runs) != 3 || runs[1].State != f.Missing || runs[1].Span != two.Span {
		t.Fatal(runs, e)
	}
	src, e := f.ReaderView("data", "1", bytes.NewReader([]byte("tailabc")), 7, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("lab", "1", []f.Member{{ID: "data", Role: "data", Version: "1", Size: 7, View: src}})
	if e != nil {
		t.Fatal(e)
	}
	view, e := v.Map("fork", full.Length, runs)
	if e != nil {
		t.Fatal(e)
	}
	if b, ok, e := f.Exact(t.Context(), view, 5, 4); e != nil || !ok || string(b) != "tail" {
		t.Fatal(b, e)
	}
	if _, ok, e := f.Exact(t.Context(), view, 0, 9); e != nil || ok {
		t.Fatal(ok, e)
	}
	wrong := records[three.Source]
	wrong.Owner.Stream = "data"
	records[three.Source] = wrong
	if _, e = f.JoinParts(t.Context(), owner, full, refs, read); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}
