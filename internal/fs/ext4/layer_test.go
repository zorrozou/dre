package ext4

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/namespace"
	"os"
	"testing"
)

func TestOfflineOverlayInventory(t *testing.T) {
	ctx := t.Context()
	path := os.Getenv("DRE_OVERLAY_FIXTURE")
	if path == "" {
		t.Skip("requires unmounted overlay backing fixture")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	view, e := f.ReaderView("origin", "1", file, 64<<20, nil)
	if e != nil {
		t.Fatal(e)
	}
	m := f.Member{ID: "origin", Role: "ext4", Version: "1", Size: 64 << 20, View: view}
	var layers []n.Layer
	files := map[n.Reference]f.Object{}
	for _, root := range []string{"upper", "base"} {
		nodes, objects, err := Inventory(ctx, m, root)
		if err != nil {
			t.Fatal(root, err)
		}
		lay, e := n.Overlay(ctx, root, nodes, false)
		if e != nil {
			t.Fatal(e)
		}
		layers = append(layers, lay)
		for k, o := range objects {
			files[n.Reference{Layer: root, Key: k}] = o
		}
	}
	out, e := n.Bind(ctx, "merged", layers, files)
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	var matched bool
	for _, o := range out {
		if o.Unresolved != "" {
			continue
		}
		count++
		t.Log(o.Links[0].Path, o.MetadataLayer, o.DataLayer, o.Size)
		if o.Links[0].Path == "cfg/mode" && o.DataLayer == "base" && o.MetadataLayer == "upper" && o.Size == 32771 {
			matched = true
		}
	}
	if !matched || count != 8 {
		t.Fatal("unexpected merge", matched, count)
	}
	for _, bad := range []string{"", "upper/mask", "../base", "base/cfg/mode", "upper/mask/no", "/upper", "base/../upper"} {
		if _, _, e := Inventory(ctx, m, bad); e == nil {
			t.Fatal(bad)
		}
	}
}

func TestAttributeBounds(t *testing.T) {
	key := "overlay.opaque"
	p := make([]byte, 128)
	p[4] = byte(len(key))
	p[5] = 4
	le.PutUint16(p[6:], 120)
	le.PutUint32(p[12:], 1)
	copy(p[20:], key)
	p[124] = 'y'
	out := map[string][]byte{}
	if err := overlayAttrs(p, 4, 4, out); err != nil || string(out["trusted.overlay.opaque"]) != "y" {
		t.Fatal(err, out)
	}
	if e := overlayAttrs(p, 4, 4, out); e == nil {
		t.Fatal("duplicate accepted")
	}
	for _, at := range []uint16{0, 4, 28, 127, 128, 65535} {
		le.PutUint16(p[6:], at)
		if e := overlayAttrs(p, 4, 4, map[string][]byte{}); e == nil {
			t.Fatal(at)
		}
	}
}
