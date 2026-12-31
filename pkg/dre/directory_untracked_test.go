package dre_test

import (
	"errors"
	"github.com/zorrozou/dre/pkg/dre"
	"testing"
)

func TestDirectoryUntrackedFilter(t *testing.T) {
	d := &dre.DirectoryReport{Pages: []dre.DirectoryPage{
		{Owner: "1", Parent: "1", Kind: "leaf-data", State: "active"},
	}}
	rec := &dre.Span{Offset: 28672, Length: 256}
	slot := &dre.DirectorySlot{Unused: &dre.Span{Offset: 48, Length: 24}, UntrackedRecord: rec}
	d.Entries = []dre.DirectoryEntry{
		{Slot: slot, Page: 0, Object: "33", Kind: "unknown", Evidence: "slack", Target: "untracked", NameHex: "6f6c64", Display: "old"},
		{Page: 0, Object: "34", Kind: "file", Evidence: "slack", Target: "deleted", NameHex: "6f6c64", Display: "old"},
	}
	q := dre.DirectoryTreeQuery{Filter: &dre.DirectoryHintFilter{State: "untracked"}}
	read := func() (dre.DirectoryTreePage, error) {
		return dre.BrowseDirectories(t.Context(), dre.Report{Directories: d}, q)
	}
	p, e := read()
	if e != nil || p.Rows != 1 || p.UnknownNames != 1 || p.UntrackedNames != 1 || p.Entries[0].Object != "33" {
		t.Fatal(p, e)
	}
	q.Filter.State = "deleted"
	p, e = read()
	if e != nil || p.Rows != 1 || p.UntrackedNames != 0 || p.Entries[0].Object != "34" {
		t.Fatal(p, e)
	}
	q.Filter.State = "untracked"
	slot.UntrackedRecord = nil
	if _, e = read(); !errors.Is(e, dre.ErrCorrupt) {
		t.Fatal(e)
	}
	slot.UntrackedRecord = rec
	d.Entries[0].Target = "deleted"
	if _, e = read(); !errors.Is(e, dre.ErrCorrupt) {
		t.Fatal(e)
	}
	d.Entries[0].Target = "untracked"
	d.Entries[0].Kind = "directory"
	d.Pages = append(d.Pages, dre.DirectoryPage{Owner: "33", Parent: "1", Kind: "block", State: "active"})
	if _, e = read(); !errors.Is(e, dre.ErrCorrupt) {
		t.Fatal("untracked ID cannot label directory", e)
	}
}
