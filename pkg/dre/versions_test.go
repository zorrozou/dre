package dre

import (
	"reflect"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestVersionNames(t *testing.T) {
	q := VersionQuery{Paths: []string{"dir/b", "dir/a", "dir2/a"}}
	a := f.Link{Path: "dir/a", Proven: true, Visibility: f.Visible, Reason: "inode"}
	b := a
	b.Path = "dir/b"
	b.Visibility = f.Deleted
	outside := a
	outside.Path = "dir2/a"
	if got := q.matching("dir", []f.Link{a, outside, a, b, b}); !reflect.DeepEqual(got, q.Paths[:2]) {
		t.Fatal(got)
	}
	for _, kind := range []string{"missing proof", "hidden", "uncertain", "empty", "raw", "case"} {
		v := a
		switch kind {
		case "missing proof":
			v.Proven = false
		case "hidden":
			v.Visibility = f.Hidden
		case "uncertain":
			v.Visibility = f.Unknown
		case "empty":
			v.Reason = ""
		case "raw":
			v.Original.Hex = "80"
		case "case":
			v.Path = "dir/A"
		}
		if got := q.matching("dir", []f.Link{v, outside}); len(got) != 0 {
			t.Fatal(kind, got)
		}
	}
	q.Jobs = []VersionRef{{JobID: strings.Repeat("a", 64)}}
	if !q.valid() {
		t.Fatal(q)
	}
	for _, p := range []string{"", "/", "..", "dir/../b", "dir//a", "dir/a", "dir/a\x00", "/dir", "a:b", "a\\b", string([]byte{0xff}), strings.Repeat("a", 4097)} {
		v := q
		v.Paths = append(v.Paths, p)
		if v.valid() {
			t.Fatal(p)
		}
	}
	q.Paths = nil
	for i := 0; i < 5; i++ {
		q.Paths = append(q.Paths, strings.Repeat(string(rune('a'+i)), 4096))
	}
	if q.valid() {
		t.Fatal("unbounded")
	}
}

func FuzzVersionSelection(fz *testing.F) {
	for _, p := range []string{"dir/a", "dir/sub/file", "dir2/a", "dir/a\x00", "dir/.", "x"} {
		fz.Add("dir", p, true)
	}
	fz.Fuzz(func(t *testing.T, dir, path string, proven bool) {
		q := VersionQuery{Paths: []string{path}, Jobs: []VersionRef{{JobID: strings.Repeat("6", 64)}}}
		if !q.valid() {
			return
		}
		l := f.Link{Path: path, Reason: "inode", Visibility: f.Visible, Proven: proven}
		got := q.matching(dir, []f.Link{l, l})
		if len(got) > 1 || len(got) == 1 && (got[0] != path || !proven || dir != "" && (!strings.HasPrefix(path, dir) || len(dir) >= len(path) || path[len(dir)] != '/')) {
			t.Fatal(got, dir)
		}
	})
}
