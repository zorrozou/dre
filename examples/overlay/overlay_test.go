package overlay_test

import (
	"bytes"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/namespace"
)

// Build a merged object with upper metadata and content in a second view.
func TestOfflineMetadataCopy(t *testing.T) {
	ctx := t.Context()
	a := f.Key{Volume: "top", Object: "12"}
	b := f.Key{Volume: "base", Object: "41"}
	high, e := n.Overlay(ctx, "writable", []n.Node{{Path: "config", Key: a, Kind: n.File, Size: 4,
		Xattrs: map[string][]byte{"trusted.overlay.metacopy": nil}}}, false)
	if e != nil {
		t.Fatal(e)
	}
	low, e := n.Overlay(ctx, "image", []n.Node{{Path: "config", Key: b, Kind: n.File, Size: 4}}, false)
	if e != nil {
		t.Fatal(e)
	}
	files := map[n.Reference]f.Object{
		{Layer: "writable", Key: a}: {Key: a, Size: 4, Status: f.Live},
		{Layer: "image", Key: b}:    {Key: b, Size: 4, Status: f.Live, Runs: []f.Run{{Span: f.Span{Length: 4}, Member: "base", Physical: 2, State: f.Data}}},
	}
	out, e := n.Bind(ctx, "merged", []n.Layer{high, low}, files)
	if e != nil || len(out) != 2 {
		t.Fatal(out, e)
	}
	if out[0].DataLayer != "image" || out[0].MetadataLayer != "writable" || out[1].Unresolved == "" {
		t.Fatal(out)
	}
	source, err := f.ReaderView("source", "1", bytes.NewReader([]byte("xxdata")), 6, nil)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.NewVolume("merged", "1", []f.Member{{ID: "base", Role: "data", Version: "1", Size: 6, View: source}})
	if err != nil {
		t.Fatal(err)
	}
	view, err := v.MapObject("config", out[0])
	if err != nil {
		t.Fatal(err)
	}
	value, ok, err := f.Exact(ctx, view, 0, 4)
	if err != nil || !ok || string(value) != "data" {
		t.Fatal(string(value), ok, err)
	}
}

// A complete inventory can contain a regular name for which data binding
// is unsafe. Preserve the evidence, the shadowing and unrelated siblings.
func TestUnresolvedOccupiesName(t *testing.T) {
	k := func(id string) f.Key { return f.Key{Volume: "v", Object: id} }
	layers := []n.Layer{
		{ID: "new", Entries: []n.Entry{{Path: "record", Key: k("19"), Kind: n.UnresolvedFile}}},
		{ID: "old", Entries: []n.Entry{{Path: "record", Key: k("8"), Kind: n.File}, {Path: "another", Key: k("9"), Kind: n.File}}},
	}
	rows, err := n.ComposeContext(t.Context(), layers)
	if err != nil || len(rows) != 3 || rows[0].Kind != n.File || rows[0].Visibility != f.Unknown || rows[0].Data != nil || rows[1].Visibility != f.Hidden || rows[2].Visibility != f.Visible || rows[2].Data == nil {
		t.Fatal(rows, err)
	}
}
