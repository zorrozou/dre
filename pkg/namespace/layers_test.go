package namespace_test

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/namespace"
	"testing"
)

func entry(name string, k n.Kind, id string) n.Entry {
	return n.Entry{Path: name, Kind: k, Key: f.Key{Volume: "v", Object: id}}
}
func TestLayerEvidence(t *testing.T) {
	opaque := entry("masked", n.Directory, "d")
	opaque.Opaque = true
	meta := entry("config", n.File, "top")
	meta.MetadataOnly = true
	layers := []n.Layer{
		{ID: "upper", Entries: []n.Entry{opaque, entry("masked/new", n.File, "fresh"), meta, {Kind: n.Whiteout, Path: "gone"}, entry("merged", n.Directory, "ma")}},
		{ID: "lower", Entries: []n.Entry{entry("masked", n.Directory, "orig"), entry("masked/old", n.File, "old"), entry("config", n.File, "content"), entry("gone", n.File, "under"), entry("merged", n.Directory, "mb"), entry("merged/ok", n.File, "ok")}},
	}
	result, e := n.Compose(layers)
	if e != nil || len(result) != 11 {
		t.Fatal(e, result)
	}
	byID := make(map[string]n.Resolution)
	for _, r := range result {
		byID[r.Metadata.Key.Object] = r
	}
	for _, id := range []string{"old", "content", "under"} {
		if byID[id].Visibility != f.Hidden || byID[id].Data == nil {
			t.Fatal(id, byID[id])
		}
	}
	for _, id := range []string{"fresh", "top", "ok"} {
		if byID[id].Visibility != f.Visible {
			t.Fatal(id, byID[id])
		}
	}
	if byID["top"].Data == nil || byID["top"].Data.Key.Object != "content" || byID["top"].Data.Layer != "lower" {
		t.Fatal(byID["top"])
	}
	r, e := n.Compose([]n.Layer{layers[0], {ID: "gap", Missing: true}, layers[1]})
	if e != nil || r[2].Visibility != f.Unknown || r[2].Data != nil || r[len(r)-1].Visibility != f.Unknown {
		t.Fatal(r, e)
	}
}
func TestRefuseInvalidNamespaces(t *testing.T) {
	redirect := entry("x", n.Directory, "1")
	redirect.Redirect = "../escape"
	for _, entries := range [][]n.Entry{
		{redirect}, {entry("a/b", n.File, "2")}, {entry("a", n.File, "1"), entry("a", n.File, "2")},
		{entry("../x", n.File, "2")}, {entry("a", n.File, "1"), entry("a/b", n.File, "2")},
	} {
		if _, e := n.Compose([]n.Layer{{ID: "test", Entries: entries}}); e == nil {
			t.Fatal(entries)
		}
	}
}
