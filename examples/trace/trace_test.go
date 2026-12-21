// Package trace_test illustrates a read of a file range across a sliced,
// striped volume. No filesystem-specific or internal imports are needed.
package trace_test

import (
	"bytes"
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	l "github.com/zorrozou/dre/pkg/layout"
	"testing"
)

func TestTraceRead(t *testing.T) {
	ctx := context.Background()
	a, e := f.ReaderView("a", "east:1", bytes.NewReader(bytes.Repeat([]byte("A"), 1024)), 1024, nil)
	if e != nil {
		t.Fatal(e)
	}
	b, e := f.ReaderView("b", "west:1", bytes.NewReader(bytes.Repeat([]byte("B"), 1024)), 1024, []f.Span{{Offset: 4, Length: 2}})
	if e != nil {
		t.Fatal(e)
	}
	graph, e := l.OpenGraph(ctx, map[string]f.View{"b": b, "a": a}, []l.Layer{
		{ID: "part", Kind: "slice", Inputs: []string{"striped"}, Offset: 3, Length: 1024},
		{ID: "striped", Kind: "stripe", Chunk: 512, Inputs: []string{"a", "b"}},
	}, "part")
	if e != nil {
		t.Fatal(e)
	}
	coverage, e := l.Trace(ctx, graph.Target, f.Span{Offset: 507, Length: 12})
	if e != nil {
		t.Fatal(e)
	}
	if coverage.Direct != 10 || coverage.Missing != 2 || len(coverage.Evidence) != 4 || coverage.Truncated {
		t.Fatal(coverage)
	}
	for i, ext := range coverage.Evidence {
		if ext.SourceID != []string{"a", "b", "b", "b"}[i] || ext.Physical != []int64{510, 0, 4, 6}[i] {
			t.Fatal(ext)
		}
		step := ext.Mapping
		if step.View != "part" || step.Address != ext.Offset+3 || step.Parent != "striped" {
			t.Fatal(step)
		}
		step = step.Next
		if step.View != "striped" || step.Parent != ext.SourceID || step.Logical != ext.Offset+3 || step.Address != ext.Physical {
			t.Fatal(step)
		}
	}
}
