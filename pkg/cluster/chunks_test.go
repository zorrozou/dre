package cluster_test

import (
	"bytes"
	"context"
	"math"
	"testing"

	g "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func chunkVolume(t *testing.T) f.Volume {
	var members []f.Member
	for i, name := range []string{"a", "b"} {
		src := bytes.Repeat([]byte{byte('A' + i)}, 1024)
		v, e := f.ReaderView(name, "v", bytes.NewReader(src), 1024, nil)
		if e != nil {
			t.Fatal(e)
		}
		members = append(members, f.Member{ID: name, Version: "v", Role: "data", Size: 1024, View: v})
	}
	v, e := f.NewVolume("v", "test", members)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestChunkTable(t *testing.T) {
	ctx := t.Context()
	v := chunkVolume(t)
	devices := []g.Device{{3, "a", 512}, {7, "b", 1024}}
	one := g.Chunk{Device: 3, State: f.Data}
	for _, bad := range [][]g.Device{nil, {{3, "b", 0}}, {{3, "a", 1025}}, {{3, "a", 10}, {3, "b", 7}}, {{3, "b", 10}, {4, "b", 10}}, {{3, "c", 7}}} {
		if _, e := g.MapChunks(ctx, v, 1, 1, bad, []g.Chunk{one}); e == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []g.Chunk{{}, {Device: 1, State: f.Data}, {Device: 3, Physical: 512, State: f.Data}, {Device: 3, Physical: math.MaxInt64, State: f.Data}, {Device: 3, State: f.Missing, Reason: "x"}, {State: f.Zero}, {State: f.Unreadable, Physical: 1, Reason: "x"}} {
		if _, e := g.MapChunks(ctx, v, 1, 1, devices, []g.Chunk{bad}); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := g.MapChunks(ctx, v, math.MaxInt64, 7, devices, []g.Chunk{one}); e == nil {
		t.Fatal("missing entries")
	}
	if _, e := g.MapChunks(ctx, v, 32769, 1, devices, func() []g.Chunk {
		xs := make([]g.Chunk, 32769)
		for i := range xs {
			xs[i] = one
		}
		return xs
	}()); e != f.ErrBudget {
		t.Fatal(e)
	}
	if _, e := g.MapChunks(ctx, v, 0, 1, devices, nil); e != nil {
		t.Fatal(e)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := g.MapChunks(stopped, v, 1, 1, devices, []g.Chunk{one}); e != context.Canceled {
		t.Fatal(e)
	}
}
func FuzzChunks(fz *testing.F) {
	fz.Add([]byte("0123456"), byte(3), byte(7))
	fz.Fuzz(func(t *testing.T, x []byte, block, used byte) {
		if len(x) < 1 || len(x) > 64 {
			return
		}
		v := chunkVolume(t)
		unit := int64(block%16) + 1
		size := int64(len(x)-1)*unit + int64(used)%unit + 1
		devices := []g.Device{{7, "b", 1024}, {3, "a", 1024}}
		var entries []g.Chunk
		for _, ch := range x {
			p := g.Chunk{State: f.Data, Physical: int64(ch>>2) * unit}
			switch ch % 4 {
			case 0:
				p.Device = 3
			case 1:
				p.Device = 7
			case 2:
				p = g.Chunk{State: f.Zero, Reason: "zero"}
			case 3:
				p = g.Chunk{State: f.Missing, Reason: "lost"}
			}
			entries = append(entries, p)
		}
		out, e := g.MapChunks(t.Context(), v, size, unit, devices, entries)
		if e != nil {
			t.Fatal(e)
		}
		at := int64(0)
		for _, r := range out {
			if r.Offset != at || r.Length < 1 {
				t.Fatal(r)
			}
			for at < r.End() {
				a := entries[at/unit]
				if a.State != r.State || a.State == f.Data && (a.Physical+at%unit != r.Physical+at-r.Offset || a.Device == 3 != (r.Member == "a")) {
					t.Fatal(r, a, at)
				}
				at++
			}
		}
		if at != size {
			t.Fatal(at, size)
		}
	})
}
