package dre

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestFolderContainsScope(t *testing.T) {
	ref := VersionRef{JobID: strings.Repeat("7", 64)}
	for _, term := range []string{"", "a/b", "a\\b", "x:y", "bad\x00", "\xff", strings.Repeat("x", 4097)} {
		q := VersionQuery{Jobs: []VersionRef{ref}, Match: &FileMatch{FolderContains: term}}
		if q.valid() {
			t.Fatal(term)
		}
	}
	term := FileMatch{FolderContains: "片区", Directory: "工程", Name: "清单.XLSX", IgnoreCase: true}
	q := VersionQuery{Jobs: []VersionRef{ref}, Match: term.prepared()}
	if !q.valid() {
		t.Fatal("bad combination")
	}
	good := "工程/东片区/核对/清单.xlsx"
	keep := f.Link{Path: good, Visibility: f.Visible, Proven: true, Reason: "model"}
	links := []f.Link{keep, keep}
	for _, p := range []string{"工程/清单.xlsx", "工程/片区清单.XLSX", "工程/片区/清单.XLSX.old", "工程/片区/../清单.XLSX", "工程2/片区/清单.xlsx", "工程/片区/清单.xlsx/sub"} {
		a := keep
		a.Path = p
		links = append(links, a)
	}
	for i := 0; i < 4; i++ {
		a := keep
		a.Path = fmt.Sprintf("工程/北片区/%d/清单.XLSX", i)
		switch i {
		case 0:
			a.Proven = false
		case 1:
			a.Visibility = f.Hidden
		case 2:
			a.Reason = ""
		case 3:
			a.Visibility = f.Unknown
		}
		links = append(links, a)
	}
	if paths, cut := q.selectLinks("工程", links); cut || len(paths) != 1 || paths[0] != good {
		t.Fatal(paths, cut)
	}
	if paths, cut := q.selectLinks("别处", links); cut || len(paths) != 0 {
		t.Fatal(paths, cut)
	}
	for i := range MaxVersionPaths {
		a := keep
		a.Path = fmt.Sprintf("工程/西片区/%d/清单.XLSX", i)
		links = append(links, a)
	}
	paths, cut := q.selectLinks("工程", links)
	if !cut || len(paths) != MaxVersionPaths || paths[0] != good {
		t.Fatal(paths, cut)
	}
	q.Match = (&FileMatch{FolderContains: "东片", Name: "清单.xlsx"}).prepared()
	if paths, cut = q.selectLinks("", links); cut || len(paths) != 1 || paths[0] != good {
		t.Fatal(paths, cut)
	}
	fmt.Println("RU04e scope", len(links), MaxVersionPaths, len(paths))
}

// Independent oracle uses a per-component rune window and EqualFold.
// It cannot match a base name or a substring split across levels.
func folderOracle(path, term string, fold bool) bool {
	parts := strings.Split(path, "/")
	n := utf8.RuneCountInString(term)
	for _, part := range parts[:len(parts)-1] {
		r := []rune(part)
		for i := 0; i+n <= len(r); i++ {
			s := string(r[i : i+n])
			if s == term || fold && strings.EqualFold(s, term) {
				return true
			}
		}
	}
	return false
}

func TestFolderContainsLiteral(t *testing.T) {
	n := 0
	for _, term := range []string{"x", "青岛", "abc", "é", "ς", "K", "β", "ß", "s", "[1]*", "ss", "Å"} {
		for _, path := range []string{"abc", "x", "青岛市/月报", "a/bc/file", "k/name", "x/Σ/B", "y/Σ/ς", "A/ſ/s", "a/SS/x", "dir/Straße/abc", "e\u0301/file", "north/é/z", "folder/βa/σ", "xx[1]*q/xx", "Å/test"} {
			for _, fold := range []bool{false, true} {
				q := FileMatch{FolderContains: term, IgnoreCase: fold}
				if !q.valid() || q.prepared().allowsPath(path) != folderOracle(path, term, fold) {
					t.Fatal(term, path, fold)
				}
				n++
			}
		}
	}
	m := FileMatch{Directory: "Docs", FolderContains: "north", IgnoreCase: true}
	if !m.prepared().allowsPath("Docs/North/x") || m.prepared().allowsPath("docs/North/x") {
		t.Fatal("exact prefix")
	}
	fmt.Println("RU04e literal", n)
}

func FuzzFolderContains(fz *testing.F) {
	fz.Add("归档/北片区/清单", "片区")
	fz.Add("Σ/ς", "ς")
	fz.Add("ab/c/d", "bc")
	fz.Fuzz(func(t *testing.T, path, term string) {
		if len(path) > 128 || len(term) > 64 || !utf8.ValidString(path) {
			return
		}
		for _, fold := range []bool{false, true} {
			q := FileMatch{FolderContains: term, IgnoreCase: fold}
			if q.valid() && q.prepared().allowsPath(path) != folderOracle(path, term, fold) {
				t.Fatal(path, term, fold)
			}
		}
	})
}
