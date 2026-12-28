package dre_test

import (
	"context"
	"encoding/hex"
	"errors"
	"github.com/zorrozou/dre/pkg/dre"
	"testing"
)

func TestDirectoryEvidence(t *testing.T) {
	d := &dre.DirectoryReport{}
	root := func(id, parent string) {
		d.Pages = append(d.Pages, dre.DirectoryPage{Span: dre.Span{Offset: int64(len(d.Pages)) * 4096, Length: 4096}, Owner: id, Generation: "42", Parent: parent, Kind: "root", State: "released"})
	}
	link := func(page int, id, name, kind string) {
		d.Entries = append(d.Entries, dre.DirectoryEntry{Page: page, Offset: d.Pages[page].Offset + int64(len(d.Entries))*32, Object: id, NameHex: hex.EncodeToString([]byte(name)), Display: name, Kind: kind, Evidence: "row", Target: "deleted"})
	}
	root("2", "2")
	d.Pages[0].State = "active"
	root("9", "2")
	root("10", "11")
	root("11", "10")
	root("12", "111")
	root("13", "2")
	link(0, "9", "nested", "directory")
	link(1, "20", "same", "file")
	link(1, "20", "same", "file")
	link(1, "20", "alias", "file")
	link(2, "21", "missing", "file")
	link(0, "13", "one", "directory")
	link(0, "13", "two", "directory")
	r := dre.Report{Directories: d}
	got, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{})
	if e != nil || got.Generated != 4 || got.FileNames != 3 || got.Detached != 5 || got.DistinctNames != 6 {
		t.Fatal(got, e)
	}
	count := map[int]int{}
	for _, row := range got.Entries {
		for _, n := range row.EntryRefs {
			count[n]++
		}
		if row.Object == "20" && row.DisplayPath != "nested/same" && row.DisplayPath != "nested/alias" {
			t.Fatal(row)
		}
		if row.Object == "13" && len(row.PageRefs) > 0 && row.NameSource != "conflict" {
			t.Fatal(row)
		}
	}
	for i := range d.Entries {
		if count[i] != 1 {
			t.Fatal(i, count)
		}
	}
	for i := range got.Entries {
		p, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Limit: 1, Offset: i})
		if e != nil || len(p.Entries) != 1 || p.Entries[0].DisplayPath != got.Entries[i].DisplayPath {
			t.Fatal(p, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = dre.BrowseDirectories(ctx, r, dre.DirectoryTreeQuery{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = dre.BrowseDirectories(t.Context(), dre.Report{}, dre.DirectoryTreeQuery{}); !errors.Is(e, dre.ErrGrant) {
		t.Fatal(e)
	}
	d.Entries[0].Display = "../changed"
	if _, e = dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{}); !errors.Is(e, dre.ErrCorrupt) {
		t.Fatal(e)
	}
}
