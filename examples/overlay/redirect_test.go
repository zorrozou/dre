package overlay_test

import (
	"bytes"
	"encoding/binary"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/namespace"
)

// Upper records a rename of directory "old" to "new". The origin
// comes from the lower directory, not from the moved file or its parent.
func TestDirectoryMove(t *testing.T) {
	ctx := t.Context()
	dir := f.Key{Volume: "01010101010101010101010101010101", Object: "12", Generation: "91"}
	body := f.Key{Volume: dir.Volume, Object: "50", Generation: "2"}
	lower, e := n.Overlay(ctx, "base", []n.Node{
		{Path: "old", Kind: n.Directory, Key: dir},
		{Path: "old/name", Kind: n.File, Key: body, Size: 4},
	}, false)
	if e != nil {
		t.Fatal(e)
	}
	origin := append([]byte{0, 0xfb, 29, 0, 1}, bytes.Repeat([]byte{1}, 16)...)
	origin = binary.LittleEndian.AppendUint32(origin, 12)
	origin = binary.LittleEndian.AppendUint32(origin, 91)
	upper := []n.Node{
		{Path: "old", Kind: n.Character, Device: 0},
		{Path: "new", Kind: n.Directory, Key: f.Key{Volume: "top", Object: "20"},
			Xattrs: map[string][]byte{"trusted.overlay.redirect": []byte("old"), "trusted.overlay.origin": origin}},
	}
	objects := map[n.Reference]f.Object{
		{Layer: "base", Key: body}: {Key: body, Status: f.Live, Size: 4, Runs: []f.Run{{Span: f.Span{Length: 4}, State: f.Data, Member: "disk", Physical: 2}}},
	}
	files, issues, e := n.BindDirectoryMoves(ctx, "merged", "top", upper, lower, objects)
	if e != nil || len(issues) != 0 || len(files) != 1 || files[0].DataLayer != "base" || len(files[0].Links) != 2 {
		t.Fatal(files, issues, e)
	}
	old, current := files[0].Links[0], files[0].Links[1]
	if old.Path != "old/name" || old.Visibility != f.Hidden || current.Path != "new/name" || !current.Proven || current.Visibility != f.Visible {
		t.Fatal(old, current)
	}
	disk, e := f.ReaderView("disk", "1", bytes.NewReader([]byte("..data")), 6, nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("merged", "1", []f.Member{{ID: "disk", Role: "data", Size: 6, Version: "1", View: disk}})
	if e != nil {
		t.Fatal(e)
	}
	view, e := vol.MapObject("moved", files[0])
	if e != nil {
		t.Fatal(e)
	}
	value, ok, e := f.Exact(ctx, view, 0, 4)
	if e != nil || !ok || string(value) != "data" {
		t.Fatal(e, ok, string(value))
	}
	// A changed generation must not grant access by the former name.
	origin[25] ^= 1
	blocked, issues, e := n.BindDirectoryMoves(ctx, "merged", "top", upper, lower, objects)
	if e != nil || len(issues) != 1 || len(blocked) != 1 || blocked[0].Unresolved == "" || blocked[0].DataLayer != "" {
		t.Fatal(blocked, issues, e)
	}
}
