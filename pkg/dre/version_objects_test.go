package dre

import (
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestObjectAliases(t *testing.T) {
	q := VersionQuery{Object: "42", Jobs: []VersionRef{{JobID: strings.Repeat("f", 64)}}}
	if !q.valid() {
		t.Fatal(q)
	}
	for _, s := range []string{strings.Repeat("a", 1025), "a\x00", string([]byte{0xff})} {
		v := q
		v.Volume = s
		if v.valid() {
			t.Fatal("volume")
		}
		v = q
		v.Generation = s
		if v.valid() {
			t.Fatal("generation")
		}
		v = q
		v.Object = s
		if v.valid() {
			t.Fatal("object")
		}
	}
	link := f.Link{Path: "dir/file", Proven: true, Reason: "inode", Visibility: f.Visible}
	other := link
	other.Path = "dir2/file"
	weak := link
	weak.Proven = false
	data := []f.Link{weak, other}
	for _, kind := range []string{"hidden", "unknown", "raw", "empty", "unsafe"} {
		v := link
		switch kind {
		case "hidden":
			v.Visibility = f.Hidden
		case "unknown":
			v.Visibility = f.Unknown
		case "raw":
			v.Original.Hex = "81"
		case "empty":
			v.Reason = ""
		case "unsafe":
			v.Path = "dir/../x"
		}
		data = append(data, v)
	}
	if paths, cut := q.selectLinks("dir", data); paths == nil || len(paths) != 0 || cut {
		t.Fatal(paths, cut)
	}
	for i := 0; i < 4; i++ {
		l := link
		l.Path = "dir/" + strings.Repeat(string(rune('a'+i)), 4092)
		data = append(data, l, l)
	}
	if paths, cut := q.selectLinks("dir", data); len(paths) != 4 || cut {
		t.Fatal(len(paths), cut)
	}
	data = append(data, link)
	if paths, cut := q.selectLinks("dir", data); len(paths) != 4 || !cut {
		t.Fatal(len(paths), cut)
	}
	q.Paths = []string{link.Path}
	if paths, cut := q.selectLinks("dir", data); len(paths) != 1 || paths[0] != link.Path || cut {
		t.Fatal(paths, cut)
	}
}

func FuzzObjectAliases(fz *testing.F) {
	for _, p := range []string{"dir/a", "dir/../a", "dir2/a", "dir/x\x00", "dir/目录", "dir/x:y"} {
		fz.Add(p, true, true)
	}
	fz.Fuzz(func(t *testing.T, path string, proven, visible bool) {
		q := VersionQuery{Object: "1"}
		l := f.Link{Path: path, Proven: proven, Reason: "fixture", Visibility: f.Hidden}
		if visible {
			l.Visibility = f.Deleted
		}
		got, cut := q.selectLinks("dir", []f.Link{l, l})
		if cut || got == nil || len(got) > 1 {
			t.Fatal("count")
		}
		q.Paths = []string{path}
		requested := q.matching("dir", []f.Link{l})
		if len(requested) != len(got) {
			t.Fatal("predicate")
		}
		if len(got) == 1 && (got[0] != path || !visible || !proven || !strings.HasPrefix(path, "dir/") || len(path) > 4096 || strings.Contains(path, "/../")) {
			t.Fatal("alias")
		}
	})
}
