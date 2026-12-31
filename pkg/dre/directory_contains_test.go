package dre_test

import (
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/zorrozou/dre/pkg/dre"
	"github.com/zorrozou/dre/pkg/names"
)

func TestDirectoryContains(t *testing.T) {
	r := hintReport()
	match := func(q dre.DirectoryHintFilter, n int) []dre.DirectoryTreeRow {
		t.Helper()
		got, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Filter: &q})
		if e != nil || got.Rows != n || len(got.Entries) != n {
			t.Fatal(q, e, n, got)
		}
		return got.Entries
	}
	// Competing names of 4 cannot label a folder, but the observed name
	// of its child 6 still identifies a local branch.
	old := match(dre.DirectoryHintFilter{FolderContains: "est", NameContains: "ant", Evidence: "slack", Chain: "detached"}, 1)
	if len(old[0].EntryRefs) != 2 || old[0].Object != "30" {
		t.Fatal(old)
	}
	for _, s := range []string{"stEd", "EAR", "early", "earl", "later", "direct", "-4]", "nestedw", "ested*"} {
		match(dre.DirectoryHintFilter{FolderContains: s}, 0)
	}
	match(dre.DirectoryHintFilter{FolderContains: "nested"}, 2)
	match(dre.DirectoryHintFilter{FolderContains: "nested", NameContains: "nested"}, 0)
	match(dre.DirectoryHintFilter{FolderContains: "nested", Under: "4"}, 0)
	match(dre.DirectoryHintFilter{FolderContains: "nested", Under: "6", NameHex: "77616e746564"}, 1)
	match(dre.DirectoryHintFilter{FolderContains: "nested", Chain: "rooted"}, 0)
	match(dre.DirectoryHintFilter{NameContains: "wanted"}, 3)
	match(dre.DirectoryHintFilter{NameContains: "directory"}, 0)
	match(dre.DirectoryHintFilter{NameContains: "WANTED"}, 0)
	match(dre.DirectoryHintFilter{NameContains: "76"}, 0)
	substitute := r.Directories.Entries[8].Display
	if rows := match(dre.DirectoryHintFilter{NameContains: substitute}, 1); rows[0].Object != "34" {
		t.Fatal(rows)
	}
	rename := func(i int, s string) {
		p, ok := (names.Path{}).Child(s)
		if !ok {
			t.Fatal(s)
		}
		x := &r.Directories.Entries[i]
		x.NameHex = hex.EncodeToString([]byte(s))
		x.Display = p.String()
	}
	rename(2, "账单\xff原件")
	rename(5, "北区-月报.xlsx")
	match(dre.DirectoryHintFilter{FolderContains: "原件", NameContains: "月报"}, 1)
	match(dre.DirectoryHintFilter{FolderContains: "单原", NameContains: "月报"}, 0)
	match(dre.DirectoryHintFilter{NameContains: "�"}, 0)
	match(dre.DirectoryHintFilter{NameContains: "原件"}, 1)
	match(dre.DirectoryHintFilter{FolderContains: "账单", NameContains: "原件"}, 0)
	for _, bad := range []string{"a/b", "x:y", "a\\b", "\x00", "a\nb", "\xff", strings.Repeat("名", 86)} {
		for _, q := range []dre.DirectoryHintFilter{{FolderContains: bad}, {NameContains: bad}} {
			if _, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Filter: &q}); !errors.Is(e, dre.ErrRange) {
				t.Fatal(bad, q, e)
			}
		}
	}
	for _, q := range []dre.DirectoryHintFilter{{Name: "alpha", NameContains: "a"}, {NameHex: "61", NameContains: "a"}} {
		if _, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Filter: &q}); !errors.Is(e, dre.ErrRange) {
			t.Fatal(q, e)
		}
	}
	// A numeric cycle remains ineligible even with an observed name.
	for i, s := range []string{"cycle-left", "cycle-right"} {
		x := dre.DirectoryEntry{Page: 4 - i, Kind: "directory", Target: "deleted", Evidence: "row", Object: []string{"7", "8"}[i], NameHex: hex.EncodeToString([]byte(s)), Display: s}
		r.Directories.Entries = append(r.Directories.Entries, x)
	}
	match(dre.DirectoryHintFilter{FolderContains: "cycle", NameContains: "wanted"}, 0)
	r.Directories.Entries[0].Display = "invalid"
	q := dre.DirectoryHintFilter{FolderContains: "absent"}
	if _, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Filter: &q}); !errors.Is(e, dre.ErrCorrupt) {
		t.Fatal(e)
	}
}

func FuzzDirectoryContains(fz *testing.F) {
	fz.Add("上游\xff证据", "整理-月表", "证据", "月表")
	fz.Add("a", "fi", "a", "FI")
	fz.Add("a", "d", "d", "")
	fz.Add("a", "b", "\x00", ":")
	fz.Fuzz(func(t *testing.T, parent, name, part, leaf string) {
		a, ok := (names.Path{}).Child(parent)
		b, valid := (names.Path{}).Child(name)
		if !ok || !valid || len(parent) > 255 || len(name) > 255 || parent == "." || parent == ".." || name == "." || name == ".." {
			return
		}
		d := &dre.DirectoryReport{Pages: []dre.DirectoryPage{
			{Owner: "1", Parent: "1", State: "active"}, {Owner: "2", Parent: "1", State: "active"},
		}, Entries: []dre.DirectoryEntry{
			{Page: 0, Object: "2", Kind: "directory", NameHex: hex.EncodeToString([]byte(parent)), Display: a.String(), Target: "allocated", Evidence: "row"},
			{Page: 1, Object: "3", Kind: "file", NameHex: hex.EncodeToString([]byte(name)), Display: b.String(), Target: "deleted", Evidence: "slack"},
		}}
		q := dre.DirectoryHintFilter{Kind: "file", FolderContains: part, NameContains: leaf}
		r, e := dre.BrowseDirectories(t.Context(), dre.Report{Directories: d}, dre.DirectoryTreeQuery{Filter: &q})
		for _, s := range []string{part, leaf} {
			if !utf8.ValidString(s) || len(s) > 255 || strings.IndexFunc(s, func(v rune) bool { return v == '/' || v == '\\' || v == ':' || unicode.IsControl(v) }) >= 0 {
				if !errors.Is(e, dre.ErrRange) {
					t.Fatal(s, e)
				}
				return
			}
		}
		want := 0
		if strings.Contains(parent, part) && strings.Contains(name, leaf) {
			want = 1
		}
		if e != nil || r.Rows != want {
			t.Fatal(q, e, parent, name, r)
		}
	})
}
