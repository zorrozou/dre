package ranges_test

import (
	"bytes"
	"compress/zlib"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

// The newest record replaces the middle of a compressed node. An earlier
// truncation remains effective even after the file grows back to size 10.
func TestRangeHistory(t *testing.T) {
	ctx := t.Context()
	owner := f.Key{Volume: "vol", Object: "2", Generation: "10"}
	w := h.Window{Timeline: "node-sequence", Start: 1, End: 3}
	stamp := func(n uint64) h.Stamp { return h.Stamp{Timeline: w.Timeline, Order: n} }
	var stored bytes.Buffer
	stored.WriteString("XY")
	enc := zlib.NewWriter(&stored)
	if _, e := enc.Write([]byte("abcdefghij")); e != nil {
		t.Fatal(e)
	}
	if e := enc.Close(); e != nil {
		t.Fatal(e)
	}
	n := int64(stored.Len())
	origin := f.Run{Span: f.Span{Length: 10}, State: f.Decoded, Unit: &f.Unit{Codec: "zlib", DecodedSize: 10, Inputs: []f.EncodedRange{{Member: "data", Physical: 2, Length: n - 2}}}}
	replace := f.Run{Span: f.Span{Offset: 3, Length: 2}, State: f.Data, Member: "data"}
	events := []h.Update{
		{Owner: owner, Source: "rev3", At: stamp(3), Size: 10, Writes: []f.Run{replace}},
		{Owner: owner, Source: "rev1", At: stamp(1), Size: 10, Writes: []f.Run{origin}},
		{Owner: owner, Source: "rev2", At: stamp(2), Size: 8},
	}
	im, e := h.ResolveRanges(ctx, w, stamp(3), owner, events)
	if e != nil || im.State != h.Present || len(im.Fragments) != 4 || im.Fragments[3].At != stamp(2) {
		t.Fatal(im, e)
	}
	runs := im.Runs()
	origin.Unit.Inputs[0].Length = 0
	im.Fragments[2].Run.Unit.Skip = 0
	if runs[2].Unit.Skip != 5 || runs[0].Unit.Inputs[0].Length != n-2 {
		t.Fatal(runs)
	}
	ref, e := f.SliceRun(runs[2], f.Span{Offset: 6, Length: 2})
	if e != nil || ref.Unit.Skip != 6 || ref.Unit.DecodedSize != 10 {
		t.Fatal(ref, e)
	}
	src, e := f.ReaderView("data", "snapshot", bytes.NewReader(stored.Bytes()), n, nil)
	if e != nil {
		t.Fatal(e)
	}
	volume, e := f.NewVolume("vol", "snapshot", []f.Member{{ID: "data", Version: "snapshot", Role: "data", Size: n, View: src}})
	if e != nil {
		t.Fatal(e)
	}
	view, e := volume.MapObject("v3", f.Object{Status: f.Live, Size: im.Size, Runs: runs})
	if e != nil {
		t.Fatal(e)
	}
	if b, ok, e := f.Exact(ctx, view, 0, 8); e != nil || !ok || string(b) != "abcXYfgh" {
		t.Fatal(b, e)
	}
	if _, ok, e := f.Exact(ctx, view, 8, 2); e != nil || ok {
		t.Fatal(ok, e)
	}
}
