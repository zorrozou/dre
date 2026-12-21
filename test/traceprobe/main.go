// Test-only consumer of the public layout API. Data arrives on stdin as
// embedded synthetic members. No path from the request is ever opened.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	l "github.com/zorrozou/dre/pkg/layout"
)

type fixture struct {
	Members []struct {
		ID   string
		Data []byte
		Gaps []f.Span
	}
	Views  []l.Layer
	Target string
	Span   f.Span
}

func main() {
	if os.Getenv("DRE_REMOTE_LAB") != "1" {
		os.Exit(2)
	}
	var input fixture
	if e := json.NewDecoder(io.LimitReader(os.Stdin, 48<<20)).Decode(&input); e != nil {
		panic(e)
	}
	sources := map[string]f.View{}
	for _, m := range input.Members {
		v, e := f.ReaderView(m.ID, "capture-1", bytes.NewReader(m.Data), int64(len(m.Data)), m.Gaps)
		if e != nil {
			panic(e)
		}
		sources[m.ID] = v
	}
	ctx := context.Background()
	g, e := l.OpenGraph(ctx, sources, input.Views, input.Target)
	if e != nil {
		panic(e)
	}
	trace, e := l.Trace(ctx, g.Target, input.Span)
	if e != nil {
		panic(e)
	}
	if len(g.LVM) != 1 || len(g.MD) != 1 || g.Target.Descriptor().Read.Length != g.LVM[0].Length || g.Target.Descriptor().Kind != "lvm2" {
		panic("unresolved graph size")
	}
	slices.Reverse(input.Views)
	for _, v := range input.Views {
		slices.Reverse(v.Inputs)
	}
	second, e := l.OpenGraph(ctx, sources, input.Views, input.Target)
	if e != nil || !reflect.DeepEqual(g.Views, second.Views) || !reflect.DeepEqual(g.Layers, second.Layers) {
		panic("unstable graph order")
	}
	again, e := l.Trace(ctx, second.Target, input.Span)
	if e != nil || !reflect.DeepEqual(trace, again) {
		panic("unstable evidence")
	}
	if e = json.NewEncoder(os.Stdout).Encode(trace); e != nil {
		panic(e)
	}
}
