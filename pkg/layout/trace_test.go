package layout_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	l "github.com/zorrozou/dre/pkg/layout"
)

type reader struct {
	f.View
	reads  int
	custom func(context.Context, f.Span, func(f.Piece) error) error
}

func (r *reader) Read(ctx context.Context, w f.Span, fn func(f.Piece) error) error {
	r.reads++
	if r.custom != nil {
		return r.custom(ctx, w, fn)
	}
	return r.View.Read(ctx, w, fn)
}

func TestPreflight(t *testing.T) {
	ctx := context.Background()
	a := &reader{View: member(t, "a", nil, 65536)}
	inputs := map[string]f.View{"a": a}
	layers := []l.Layer{
		{ID: "disk", Kind: "md", Length: 1024, Inputs: []string{"a"}},
		{ID: "part", Kind: "slice", Length: 1025, Inputs: []string{"disk"}},
	}
	if _, e := l.OpenGraph(ctx, inputs, layers, "part"); e == nil || a.reads != 0 {
		t.Fatal(e, a.reads)
	}
	layers[1].Length = 512
	if _, e := l.OpenGraph(ctx, inputs, append(layers, l.Layer{ID: "other", Kind: "linear", Inputs: []string{"disk", "a"}}), "part"); e == nil || a.reads != 0 {
		t.Fatal(e, a.reads)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := l.OpenGraph(stop, inputs, layers, "part"); !errors.Is(e, context.Canceled) || a.reads != 0 {
		t.Fatal(e, a.reads)
	}
	if _, e := l.OpenGraph(ctx, inputs, layers, "part"); e == nil || a.reads == 0 {
		t.Fatal(e, a.reads)
	}
}

func TestTraceRejectsTruncation(t *testing.T) {
	ctx := context.Background()
	a := &reader{View: member(t, "a", nil, 65536)}
	for mode := 0; mode < 8; mode++ {
		a.custom = func(_ context.Context, w f.Span, fn func(f.Piece) error) error {
			p := f.Piece{Bytes: []byte{0}}
			p.Length = 1
			p.State = f.Data
			p.SourceID = "a"
			switch mode {
			case 0:
				return nil
			case 1:
				p.Offset = 1
			case 2:
				p.Length = 2
			case 3:
				p.State = f.Rebuilt
			case 4:
				p.SourceID = ""
			case 5:
				p.Mapping = &f.Mapping{View: "a", Kind: "bad"}
				p.Mapping.Next = p.Mapping
			case 6:
				p.Derivation = &f.Derivation{View: "mirror", Method: "mirror-fallback", Inputs: []f.Contribution{{State: f.Data}}}
			case 7:
				for i := int64(0); i < w.Length; i++ {
					p.Offset = i
					p.Physical = i * 2
					if err := fn(p); err != nil {
						return err
					}
				}
				return nil
			}
			fn(p) // A malformed reader might swallow the callback failure.
			return nil
		}
		cov, e := l.Trace(ctx, a, f.Span{Length: 65536})
		if e == nil || !reflect.DeepEqual(cov, l.Coverage{}) || mode == 7 && !errors.Is(e, f.ErrBudget) {
			t.Fatal(mode, e)
		}
	}
}

func TestTraceDetached(t *testing.T) {
	a := &reader{View: member(t, "a", nil, 65536)}
	trace := &f.Mapping{View: "slice", Kind: "slice", Parent: "a", Address: 55}
	d := &f.Derivation{View: "md", Method: "mirror-fallback", Inputs: []f.Contribution{{Slot: 0, State: f.Data, SourceID: "a", Physical: 55, Mapping: trace}, {Slot: 1, State: f.Missing}}}
	a.custom = func(_ context.Context, w f.Span, fn func(f.Piece) error) error {
		p := f.Piece{Bytes: []byte{0}}
		p.Span = w
		p.Physical = 55
		p.SourceID = "a"
		p.State = f.Data
		p.Mapping = trace
		p.Derivation = d
		e := fn(p)
		trace.Address = 400
		d.Inputs[0].Physical = 401
		return e
	}
	c, e := l.Trace(context.Background(), a, f.Span{Length: 1})
	if e != nil || c.Direct != 1 || c.Fallback != 1 || len(c.Evidence) != 1 {
		t.Fatal(c, e)
	}
	x := c.Evidence[0]
	contrib := x.Derivation.Inputs[0]
	if x.Mapping.Address != 55 || contrib.Mapping.Address != 55 || contrib.Physical != 55 {
		t.Fatal(x, contrib)
	}
}

type drift struct {
	f.View
	times int
}

func (d *drift) Descriptor() f.Descriptor {
	d.times++
	x := d.View.Descriptor()
	if d.times > 2 {
		x.Version = "later"
	}
	return x
}

func TestViewChangedBetweenPasses(t *testing.T) {
	v := &drift{View: member(t, "disk", nil, 2048)}
	if g, e := l.OpenGraph(context.Background(), map[string]f.View{"disk": v}, nil, "disk"); e == nil || g.Target != nil {
		t.Fatal(e, g)
	}
}
