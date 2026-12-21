package chunks_test

import (
	"bytes"
	"testing"

	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

func TestDeviceIndex(t *testing.T) {
	ctx := t.Context()
	primary, e := f.ReaderView("local", "7", bytes.NewReader([]byte("aabb")), 4, nil)
	if e != nil {
		t.Fatal(e)
	}
	extra, e := f.ReaderView("extra", "9", bytes.NewReader([]byte("xyzt")), 4, nil)
	if e != nil {
		t.Fatal(e)
	}
	slots := []cluster.Device{{Slot: 9, Member: "extra", Size: 4}, {Slot: 0, Member: "local", Size: 4}}
	entries := []cluster.Chunk{{Device: 9, Physical: 1, State: f.Data}, {State: f.Data}, {State: f.Zero, Reason: "sparse marker"}, {Device: 9, Physical: 1, State: f.Data}}
	for _, missing := range []bool{false, true} {
		if missing {
			extra = nil
		}
		v, e := f.NewVolume("vol", "v", []f.Member{{ID: "local", Role: "data", Size: 4, View: primary, Version: "7"}, {ID: "extra", Role: "body", Size: 4, View: extra, Version: "9"}})
		if e != nil {
			t.Fatal(e)
		}
		runs, e := cluster.MapChunks(ctx, v, 7, 2, slots, entries)
		if e != nil {
			t.Fatal(e)
		}
		file, e := v.Map("file", 7, runs)
		if e != nil {
			t.Fatal(e)
		}
		t1, e := layout.Trace(ctx, file, f.Span{Length: 7})
		if e != nil || t1.KnownZero != 2 || missing && t1.Missing != 3 {
			t.Fatal(t1, e)
		}
		got, ok, e := f.Exact(ctx, file, 0, 7)
		if e != nil || ok == missing || ok && string(got) != "yzaa\x00\x00y" {
			t.Fatal(got, ok, e)
		}
	}
}
