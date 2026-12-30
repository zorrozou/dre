package dre_test

import (
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	"github.com/zorrozou/dre/pkg/names"
)

func hintReport() dre.Report {
	d := &dre.DirectoryReport{}
	root := func(id, parent string) {
		d.Pages = append(d.Pages, dre.DirectoryPage{Owner: id, Generation: "2", Parent: parent, Kind: "root", State: "released"})
	}
	root("2", "2")
	d.Pages[0].State = "active"
	root("4", "2")
	root("6", "4")
	root("7", "8")
	root("8", "7")
	root("10", "11")
	name := func(owner int, object, kind, raw, evidence string) {
		label, _ := (names.Path{}).Child(raw)
		d.Entries = append(d.Entries, dre.DirectoryEntry{Page: owner, Object: object, Kind: kind, NameHex: hex.EncodeToString([]byte(raw)), Display: label.String(), Target: "deleted", Evidence: evidence})
	}
	name(0, "4", "directory", "earlier", "row")
	name(0, "4", "directory", "later", "slack")
	name(1, "6", "directory", "nested", "row")
	name(2, "30", "file", "wanted", "row")
	name(2, "30", "file", "wanted", "slack")
	name(2, "30", "file", "other", "row")
	name(3, "31", "file", "wanted", "row")
	name(5, "32", "file", "wanted", "row")
	name(0, "33", "file", "\xff", "row")
	name(0, "34", "file", d.Entries[8].Display, "row")
	return dre.Report{Directories: d}
}

func TestDirectoryHintFilters(t *testing.T) {
	r := hintReport()
	all, err := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{})
	if err != nil || all.SourceRows != nil || all.Rows == 0 {
		t.Fatal(all, err)
	}
	filtered := func(f dre.DirectoryHintFilter, n int) []dre.DirectoryTreeRow {
		t.Helper()
		q := dre.DirectoryTreeQuery{Filter: &f}
		got, err := dre.BrowseDirectories(t.Context(), r, q)
		if err != nil || got.Rows != n || len(got.Entries) != n || got.SourceRows == nil || *got.SourceRows != all.Rows {
			t.Fatal(f, got, err)
		}
		q.Summary = true
		summary, e := dre.BrowseDirectories(t.Context(), r, q)
		rows := got.Entries
		got.Entries = nil
		if e != nil || !reflect.DeepEqual(got, summary) {
			t.Fatal(f, e, summary)
		}
		for _, item := range rows {
			found := false
			for _, original := range all.Entries {
				if reflect.DeepEqual(item, original) {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("filter changed row", item)
			}
		}
		return rows
	}
	filtered(dre.DirectoryHintFilter{Name: "wanted"}, 3)
	filtered(dre.DirectoryHintFilter{Name: "WANTED"}, 0)
	filtered(dre.DirectoryHintFilter{Parent: "6", Object: "30"}, 2)
	rows := filtered(dre.DirectoryHintFilter{Parent: "6", Name: "wanted", Kind: "file", Evidence: "slack"}, 1)
	if len(rows[0].EntryRefs) != 2 || !rows[0].Detached || rows[0].DisplayPath != "[directory-4]/nested/wanted" {
		t.Fatal(rows)
	}
	conflict := filtered(dre.DirectoryHintFilter{Object: "4", NameSource: "conflict"}, 1)
	if len(conflict[0].EntryRefs) != 0 || !conflict[0].Detached {
		t.Fatal(conflict)
	}
	filtered(dre.DirectoryHintFilter{Name: "earlier", Object: "4", NameSource: "observed"}, 1)
	filtered(dre.DirectoryHintFilter{Parent: "6", Name: "other", Evidence: "slack"}, 0)
	filtered(dre.DirectoryHintFilter{Object: "6", Evidence: "journal"}, 0)
	// The visible label of an undecodable name may itself be a literal
	// name on disk. Neither is an alias for the other.
	encoded := filtered(dre.DirectoryHintFilter{NameHex: "FF"}, 1)
	literal := filtered(dre.DirectoryHintFilter{Name: r.Directories.Entries[8].Display}, 1)
	if encoded[0].Object != "33" || literal[0].Object != "34" {
		t.Fatal(encoded, literal)
	}
	filtered(dre.DirectoryHintFilter{NameSource: "root", Kind: "directory", State: "active"}, 1)
	filtered(dre.DirectoryHintFilter{NameSource: "generated", Name: "[directory-7]"}, 0)
	r.Directories.Entries[0].Display = "bad"
	if _, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Filter: &dre.DirectoryHintFilter{Object: "31"}}); !errors.Is(e, dre.ErrCorrupt) {
		t.Fatal("filter hid damaged unselected entry", e)
	}
}

func TestDirectoryHintBounds(t *testing.T) {
	for _, filter := range []dre.DirectoryHintFilter{
		{}, {Name: "a", NameHex: "61"}, {Name: "a/b"}, {Name: "."}, {Name: ".."}, {Name: "\x00"},
		{Name: "\xff"}, {Name: strings.Repeat("a", 256)}, {NameHex: "xx"}, {NameHex: "1"}, {NameHex: "2F"}, {NameHex: "00"},
		{NameHex: strings.Repeat("ff", 256)}, {Object: "1/2"}, {Parent: "\x01"}, {Kind: "any"}, {State: "all"},
		{NameSource: "other"}, {Evidence: "normal"},
	} {
		if _, e := dre.BrowseDirectories(t.Context(), hintReport(), dre.DirectoryTreeQuery{Filter: &filter}); !errors.Is(e, dre.ErrRange) {
			t.Fatal(filter, e)
		}
	}
}

func FuzzDirectoryHintName(fuzz *testing.F) {
	for _, name := range []string{"wanted", "earlier", "\xff", "a/b", "\x00", "..", "~dre-", "京", strings.Repeat("x", 255)} {
		fuzz.Add(name)
	}
	fuzz.Fuzz(func(t *testing.T, name string) {
		if len(name) > 260 || name == "" {
			return
		}
		r := hintReport()
		filter := dre.DirectoryHintFilter{NameHex: hex.EncodeToString([]byte(name))}
		result, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Filter: &filter})
		if len(name) > 255 || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
			if !errors.Is(e, dre.ErrRange) {
				t.Fatal("invalid component", e)
			}
			return
		}
		if e != nil {
			t.Fatal(e)
		}
		refs := map[int]bool{}
		for _, row := range result.Entries {
			if len(row.EntryRefs) == 0 {
				t.Fatal(row)
			}
			for _, i := range row.EntryRefs {
				if refs[i] || r.Directories.Entries[i].NameHex != filter.NameHex {
					t.Fatal(i)
				}
				refs[i] = true
			}
		}
		for i, entry := range r.Directories.Entries {
			if (entry.NameHex == filter.NameHex) != refs[i] {
				t.Fatal("observed name omitted", i)
			}
		}
	})
}
