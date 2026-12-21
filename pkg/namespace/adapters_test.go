package namespace_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/namespace"
)

func node(path string, kind n.Kind) n.Node {
	return n.Node{Path: path, Kind: kind, Key: f.Key{Volume: "v", Object: path}}
}
func attr(k n.Node, key, val string) n.Node { k.Xattrs = map[string][]byte{key: []byte(val)}; return k }
func visible(t *testing.T, layers ...n.Layer) []string {
	t.Helper()
	rows, err := n.ComposeContext(t.Context(), layers)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		if r.Kind == n.File && r.Visibility == f.Visible {
			got = append(got, r.Path)
		}
	}
	slices.Sort(got)
	return got
}
func TestWhiteoutEncodingsDoNotCross(t *testing.T) {
	ctx := t.Context()
	base, e := n.Overlay(ctx, "base", []n.Node{node("report", n.File), node("k", n.File)}, false)
	if e != nil {
		t.Fatal(e)
	}
	nodes := []n.Node{node(".wh.report", n.File), node("k", n.Character)}
	native, e := n.Overlay(ctx, "top", nodes, false)
	if e != nil {
		t.Fatal(e)
	}
	if v := visible(t, native, base); !slices.Equal(v, []string{".wh.report", "report"}) {
		t.Fatal(v)
	}
	archive, e := n.OCI(ctx, "diff", nodes[:1])
	if e != nil {
		t.Fatal(e)
	}
	if v := visible(t, archive, base); !slices.Equal(v, []string{"k"}) {
		t.Fatal(v)
	}
	for _, user := range []bool{true, false} {
		prefix := "trusted.overlay."
		if user {
			prefix = "user.overlay."
		}
		x, e := n.Overlay(ctx, "up", []n.Node{attr(node(".", n.Directory), prefix+"opaque", "x"), attr(node("k", n.File), prefix+"whiteout", "y")}, user)
		if e != nil {
			t.Fatal(e)
		}
		if v := visible(t, x, base); !slices.Equal(v, []string{"report"}) {
			t.Fatal(v)
		}
	}
	special := node("k", n.Character)
	special.Device = 3
	mid, e := n.Overlay(ctx, "mid", []n.Node{special}, false)
	if e != nil || mid.Entries[0].Kind != n.Special {
		t.Fatal(e)
	}
	if v := visible(t, mid, base); !slices.Equal(v, []string{"report"}) {
		t.Fatal(v)
	}
}
func TestOCISameLayerRecreationAndOpaque(t *testing.T) {
	ctx := t.Context()
	base, e := n.OCI(ctx, "base", []n.Node{node("dir", n.Directory), node("dir/private", n.File), node("over", n.File), node("ok", n.File)})
	if e != nil {
		t.Fatal(e)
	}
	for _, marker := range []string{".wh.dir", "dir/.wh..wh..opq"} {
		nodes := []n.Node{node("dir", n.Directory), node("dir/public", n.File), node(marker, n.File), node("over", n.File), node(".wh.over", n.File)}
		diff, err := n.OCI(ctx, "diff", nodes)
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(nodes)
		other, e := n.OCI(ctx, "diff", nodes)
		if e != nil || !reflect.DeepEqual(diff, other) {
			t.Fatal(diff, other, e)
		}
		if got := visible(t, diff, base); !slices.Equal(got, []string{"dir/public", "ok", "over"}) {
			t.Fatal(got)
		}
	}
	root, e := n.OCI(ctx, "diff", []n.Node{node("new", n.File), node(".wh..wh..opq", n.File)})
	if e != nil || !slices.Equal(visible(t, root, base), []string{"new"}) {
		t.Fatal(root, e)
	}
}
func TestRejectAmbiguousLayers(t *testing.T) {
	ctx := t.Context()
	badWhite := attr(node("file", n.File), "trusted.overlay.whiteout", "")
	badWhite.Size = 1
	mixed := attr(node("file", n.File), "trusted.overlay.metacopy", "")
	mixed.Xattrs["trusted.overlay.whiteout"] = nil
	for _, v := range []n.Node{
		badWhite, mixed, attr(node("f", n.File), "trusted.overlay.metacopy", "digest"),
		attr(node("f", n.File), "trusted.overlay.redirect", "target"),
		attr(node(".", n.Directory), "trusted.overlay.opaque", "invalid"),
		node("a/../b", n.File), node("a/b", n.File), node("/outside", n.File), node("x:y", n.File), node(".", n.File),
	} {
		if _, e := n.Overlay(ctx, "top", []n.Node{v}, false); e == nil {
			t.Fatal(v)
		}
	}
	bad := node(".wh.name", n.File)
	bad.Size = 5
	for _, v := range []n.Node{bad, node(".wh.", n.File), node(".wh...", n.File), node(".wh..", n.File), node("q/.wh..wh..opq", n.File), node(".wh.sub", n.Directory)} {
		if _, e := n.OCI(ctx, "diff", []n.Node{v}); e == nil {
			t.Fatal(v)
		}
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := n.OCI(c, "diff", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := n.Bind(c, "volume", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestBindMissingAndAliases(t *testing.T) {
	ctx := t.Context()
	top := node("a", n.File)
	top.Key.Volume = "upper"
	b := top
	b.Path = "b"
	m := []n.Node{attr(top, "trusted.overlay.metacopy", ""), attr(b, "trusted.overlay.metacopy", "")}
	high, e := n.Overlay(ctx, "u", m, false)
	if e != nil {
		t.Fatal(e)
	}
	direct := []n.Node{node("a", n.File), node("b", n.File)}
	low, e := n.Overlay(ctx, "l", direct, false)
	if e != nil {
		t.Fatal(e)
	}
	objects := map[n.Reference]f.Object{}
	for _, v := range []n.Layer{high, low} {
		for _, entry := range v.Entries {
			objects[n.Reference{Layer: v.ID, Key: entry.Key}] = f.Object{Key: entry.Key, Status: f.Live, Size: 3, Runs: []f.Run{{Span: f.Span{Length: 3}, Member: v.ID, State: f.Data}}}
		}
	}
	for _, layers := range [][]n.Layer{{high, low}, {high, {ID: "absent", Missing: true}, low}, {{ID: "absent", Missing: true}, high, low}} {
		out, e := n.Bind(ctx, "v", layers, objects)
		if e != nil || len(out) != 3 {
			t.Fatal(out, e)
		}
		for _, o := range out {
			if o.Unresolved == "" || o.DataLayer != "" || o.Runs[0].State != f.Missing {
				t.Fatal("conflicting metacopy alias or hidden object escaped", o)
			}
		}
	}
	high.Entries = high.Entries[:1]
	k := n.Reference{Layer: "l", Key: direct[0].Key}
	lower := objects[k]
	lower.Size = 4
	objects[k] = lower
	out, e := n.Bind(ctx, "v", []n.Layer{high, low}, objects)
	if e != nil || out[0].Unresolved == "" {
		t.Fatal(out, e)
	}
}

func TestOriginUsesUUIDObjectGenerationAndByteOrder(t *testing.T) {
	ctx := t.Context()
	h := make([]byte, 29)
	h[1], h[2], h[4], h[5], h[21], h[25] = 251, 29, 1, 2, 15, 37
	upper := node("q", n.File)
	upper.Xattrs = map[string][]byte{"trusted.overlay.metacopy": nil, "trusted.overlay.origin": h}
	lo := node("q", n.File)
	lo.Key = f.Key{Volume: "02000000000000000000000000000000", Object: "15", Generation: "37"}
	lower, e := n.Overlay(ctx, "low", []n.Node{lo}, false)
	if e != nil {
		t.Fatal(e)
	}
	check := func(want bool) {
		t.Helper()
		hi, e := n.Overlay(ctx, "hi", []n.Node{upper}, false)
		if e != nil {
			t.Fatal(e)
		}
		rows, e := n.Compose([]n.Layer{hi, lower})
		if e != nil || (rows[0].Data != nil) != want || want != (rows[0].Visibility == f.Visible) {
			t.Fatal(rows, e)
		}
	}
	check(true)
	for _, i := range []int{8, 21, 25} {
		h[i] ^= 1
		check(false)
		h[i] ^= 1
	}
	h[3], h[21], h[24], h[25], h[28] = 1, 0, 15, 0, 37
	check(true)
	if _, e := n.Overlay(ctx, "hi", []n.Node{upper}, true); e == nil {
		t.Fatal("wrong namespace silently ignored")
	}
	h[3] = 4
	if _, e := n.Overlay(ctx, "hi", []n.Node{upper}, false); e == nil {
		t.Fatal("upper handle accepted")
	}
}

// No lookup, alias or origin hint may turn a user-created marker into
// permission to read a lower file. An unrelated sibling remains usable.
func TestUserMetacopyDoesNotSelectLower(t *testing.T) {
	ctx := t.Context()
	unknown := attr(node("report", n.File), "user.overlay.metacopy", "")
	unknown.Size = 5
	unknown.Xattrs["user.overlay.origin"] = []byte("untrusted")
	other := node("safe", n.File)
	other.Size = 5
	base := node("report", n.File)
	base.Key.Volume = "other"
	base.Size = 5
	top, e := n.Overlay(ctx, "top", []n.Node{unknown, other}, true)
	if e != nil {
		t.Fatal(e)
	}
	low, e := n.Overlay(ctx, "base", []n.Node{base}, true)
	if e != nil {
		t.Fatal(e)
	}
	rows, e := n.ComposeContext(ctx, []n.Layer{top, low})
	if e != nil || len(rows) != 3 || rows[0].Kind != n.File || rows[0].Visibility != f.Unknown || rows[0].Data != nil || rows[1].Visibility != f.Visible || rows[2].Visibility != f.Hidden {
		t.Fatal(rows, e)
	}
	files := map[n.Reference]f.Object{}
	for _, row := range rows {
		files[row.Metadata] = f.Object{Key: row.Metadata.Key, Status: f.Live, Size: 5, Runs: []f.Run{{Span: f.Span{Length: 5}, Member: "v", State: f.Data}}}
	}
	out, e := n.Bind(ctx, "merged", []n.Layer{top, low}, files)
	if e != nil || len(out) != 3 {
		t.Fatal(out, e)
	}
	for i, o := range out {
		if i == 1 {
			if o.Unresolved != "" || o.DataLayer != "top" || o.Runs[0].State != f.Data {
				t.Fatal(o)
			}
		} else if o.Unresolved == "" || o.DataLayer != "" || o.Runs[0].State != f.Missing || o.Links[0].Proven {
			t.Fatal(o)
		}
	}
	// A third layer must stop at this name, even if the bottom has data.
	cap := n.Layer{ID: "third", Entries: []n.Entry{{Kind: n.File, Path: "report", Key: unknown.Key, MetadataOnly: true}}}
	rows, e = n.ComposeContext(ctx, []n.Layer{cap, top, low})
	if e != nil || rows[0].Data != nil || rows[0].Visibility != f.Unknown || rows[1].Visibility != f.Hidden || rows[1].Data != nil {
		t.Fatal(rows, e)
	}
	for _, k := range []n.Entry{
		{Path: "report", Kind: n.UnresolvedFile, Key: base.Key, MetadataOnly: true},
		{Path: "report", Kind: n.UnresolvedFile, Key: base.Key, Opaque: true},
		{Path: "report", Kind: n.UnresolvedFile},
	} {
		if _, e := n.Compose([]n.Layer{{ID: "bad", Entries: []n.Entry{k}}}); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(k, e)
		}
	}
	unknown.Size = 0
	unknown.Xattrs["user.overlay.whiteout"] = nil
	if _, e := n.Overlay(ctx, "bad", []n.Node{unknown}, true); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}
