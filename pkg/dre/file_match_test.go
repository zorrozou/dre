package dre

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestFileMatchScope(t *testing.T) {
	job := VersionRef{JobID: strings.Repeat("1", 64)}
	minus, zero, one := int64(-1), int64(0), int64(1)
	for i, bad := range []FileMatch{
		{}, {IgnoreCase: true}, {Directory: "."}, {Directory: "../copy"}, {Directory: "dir", IgnoreCase: true},
		{Name: ".."}, {Name: "."}, {Name: "a/b"}, {Contains: "a\\b"}, {Suffix: ":stream"},
		{Name: "x", Suffix: "y"}, {Name: "x", Contains: "z"}, {Name: string([]byte{0xff})},
		{Suffix: "text\x00"}, {Contains: strings.Repeat("a", 4097)},
		{MinSize: &minus}, {MaxSize: &minus}, {MinSize: &one, MaxSize: &zero},
	} {
		if (VersionQuery{Match: &bad, Jobs: []VersionRef{job}}).valid() {
			t.Fatal("accepted", i)
		}
	}
	m := FileMatch{MaxSize: &zero}
	if !m.valid() || !m.allowsSize(0) || m.allowsSize(1) {
		t.Fatal("empty files")
	}
	for _, q := range []VersionQuery{
		{Match: &m, Volume: "a"}, {Match: &m, Generation: "1"}, {Match: &m, Paths: []string{"a"}}, {Match: &m, Object: "a"},
	} {
		q.Jobs = []VersionRef{job}
		if q.valid() {
			t.Fatal("combined selectors")
		}
	}
	term := FileMatch{Directory: "dir", Contains: "清单", Suffix: ".TXT", IgnoreCase: true}
	q := VersionQuery{Match: term.prepared(), Jobs: []VersionRef{job}}
	if !q.valid() || term.Suffix != ".TXT" {
		t.Fatal("criteria")
	}
	keep := f.Link{Path: "dir/folder/清单.txt", Proven: true, Reason: "directory", Visibility: f.Visible}
	links := []f.Link{keep, keep}
	for _, p := range []string{"DIR/清单.txt", "dir2/清单.txt", "dir/清单/report.txt", "dir/清单.jpg", "dir/../清单.txt", "dir/folder/清单.txt/other"} {
		copy := keep
		copy.Path = p
		links = append(links, copy)
	}
	for i := 0; i < 3; i++ {
		copy := keep
		copy.Path = fmt.Sprintf("dir/清单%d.txt", i)
		switch i {
		case 0:
			copy.Proven = false
		case 1:
			copy.Visibility = f.Hidden
		case 2:
			copy.Reason = ""
		}
		links = append(links, copy)
	}
	if v, cut := q.selectLinks("dir", links); cut || len(v) != 1 || v[0] != keep.Path {
		t.Fatal(v, cut)
	}
	if v, _ := q.selectLinks("other", links); len(v) != 0 {
		t.Fatal(v)
	}
	for i := 0; i < MaxVersionPaths; i++ {
		copy := keep
		copy.Path = fmt.Sprintf("dir/%d-清单.txt", i)
		links = append(links, copy)
	}
	if v, cut := q.selectLinks("", links); !cut || len(v) != MaxVersionPaths {
		t.Fatal(v, cut)
	}
}

func TestFileMatchLiteral(t *testing.T) {
	for _, pair := range [][2]string{{"Σ", "ς"}, {"σ", "Σ"}, {"k", "K"}, {"ſ", "s"}, {"[x]*.txt", "[X]*.TXT"}, {"é", "e\u0301"}, {"ss", "ß"}, {"*.txt", "a.txt"}} {
		q := FileMatch{Name: pair[0], IgnoreCase: true}
		if q.prepared().allowsPath(pair[1]) != strings.EqualFold(pair[0], pair[1]) {
			t.Fatal(pair)
		}
	}
}

func FuzzFileMatchCase(fz *testing.F) {
	for _, s := range []string{"kKK", "École", "Σςσ", "清单.TXT", "*.zip", "Straße", "\x00", "\xff"} {
		fz.Add(s, s)
	}
	fz.Fuzz(func(t *testing.T, a, b string) {
		if len(a) > 4096 || len(b) > 4096 || !utf8.ValidString(a) || !utf8.ValidString(b) {
			return
		}
		x, y := foldName(a), foldName(b)
		if x != foldName(x) || !strings.EqualFold(a, x) || (x == y) != strings.EqualFold(a, b) {
			t.Fatal("inconsistent folding")
		}
	})
}
