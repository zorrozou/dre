package engine

import (
	"context"
	"errors"
	"slices"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type guardTestMethod struct {
	u.Provider
	list  []f.Span
	batch f.Batch
	err   error
}

func (g *guardTestMethod) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) { return g, nil }
func (g *guardTestMethod) Next(context.Context, uint64, int) (f.Batch, error)         { return g.batch, nil }
func (g *guardTestMethod) CarveClaims(_ context.Context, scanner f.Scanner, emit func(f.Span) error) error {
	if scanner != g {
		return c.ErrIdentity
	}
	// Even a provider that ignores callback errors must be stopped.
	for _, w := range g.list {
		_ = emit(w)
	}
	return g.err
}

func TestCarveGuardBoundaries(t *testing.T) {
	ctx := t.Context()
	span := func(n, k int64) c.Span { return c.Span{Offset: n, Length: k} }
	apply := func(ctx context.Context, g *guardTestMethod) (*carveMask, error) {
		m := &carveMask{view: c.ViewDescriptor{Read: span(73, 10000)}}
		err := m.claimMap(ctx, g, f.Volume{}, f.Probe{Matched: true, VolumeID: "test", BlockSize: 4096})
		return m, err
	}
	done := f.Batch{Done: true}
	ok := &guardTestMethod{list: []f.Span{span(9999, 1), span(4095, 1), span(9, 14)}, batch: done}
	got, e := apply(ctx, ok)
	want := []c.Span{span(73, 4096), span(73+8192, 1808)}
	if e != nil || !slices.Equal(got.claims, want) {
		t.Fatal(e, got.claims)
	}
	if got.assess(span(73+4096, 4096)).State != "free" || got.assess(span(73+4096, 4097)).State != "claimed" {
		t.Fatal(got.claims)
	}
	for _, w := range []c.Span{span(0, 0), span(-1, 1), span(10000, 1), span(8192, 1809), span(73, 1<<63-1)} {
		bad := &guardTestMethod{list: []f.Span{span(100, 7), w, span(4096, 8)}, batch: done}
		if _, e := apply(ctx, bad); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(w, e)
		}
	}
	for _, bad := range []*guardTestMethod{
		{batch: f.Batch{Done: true, Objects: []f.Object{{}}}},
		{batch: f.Batch{Done: true, Issues: []f.Finding{{Check: "index", Result: "incomplete", Reason: "no current map"}}}},
		{batch: done, err: c.ErrBudget},
	} {
		if _, e := apply(ctx, bad); e == nil {
			t.Fatal("invalid carving guard accepted")
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := apply(stopped, ok); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
