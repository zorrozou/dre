package dre

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestDirectoryGapReference(t *testing.T) {
	d := &DirectoryReport{Pages: []DirectoryPage{{Owner: "0", Parent: "0", State: "active"}, {Owner: "1", Parent: "0", State: "released"}, {Owner: "2", Parent: "1", State: "released"}}}
	d.Entries = []DirectoryEntry{
		entryExample(1, "2", "directory", "sub"),
		entryExample(2, "3", "file", "leaf"),
		entryExample(2, "3", "file", "leaf"),
		entryExample(0, "4", "file", "[directory-1]"),
		entryExample(1, "5", "file", "other"),
	}
	d.Entries[2].Evidence = "slack"
	ctx := t.Context()
	r := Report{Directories: d}
	for i := range d.Entries {
		filter := &DirectoryHintFilter{GapOf: &i}
		encoded, e := json.Marshal(filter)
		if e != nil || string(encoded) != "{\"gap_of\":"+strconv.Itoa(i)+"}" {
			t.Fatal(i, string(encoded), e)
		}
		p, e := BrowseDirectories(ctx, r, DirectoryTreeQuery{Filter: filter})
		if e != nil || p.SourceRows == nil || *p.SourceRows != 6 {
			t.Fatal(i, p, e)
		}
		if i == 3 {
			if p.Rows != 0 || p.Observations != 0 || len(p.Entries) != 0 {
				t.Fatal("rooted name selected", p)
			}
			c, e := summarizeDirectoryCoverage(ctx, r, "test", DirectoryCoverageQuery{Filter: filter, Limit: 2})
			if e != nil || c.GapGroups != 0 || c.MatchedRows != 0 {
				t.Fatal(c, e)
			}
			continue
		}
		if p.Rows != 3 || p.Observations != 4 {
			t.Fatal(i, p)
		}
		// Resolve the anchor before applying a name or evidence predicate.
		filter.Evidence = "slack"
		filter.Kind = "file"
		p, e = BrowseDirectories(ctx, r, DirectoryTreeQuery{Filter: filter, Limit: 1})
		if e != nil || p.Rows != 1 || len(p.Entries) != 1 || !reflect.DeepEqual(p.Entries[0].EntryRefs, []int{1, 2}) {
			t.Fatal(i, p, e)
		}
	}
	zero := 0
	for _, n := range []int{-1, len(d.Entries), 32768, int(^uint(0) >> 1)} {
		if _, e := BrowseDirectories(ctx, r, DirectoryTreeQuery{Filter: &DirectoryHintFilter{GapOf: &n}}); !errors.Is(e, ErrRange) {
			t.Fatal(n, e)
		}
	}
	for _, f := range []DirectoryHintFilter{
		{GapOf: &zero, GapTarget: "deleted"}, {GapOf: &zero, GapReason: "missing-name"}, {GapOf: &zero, GapObject: "1"},
		{GapOf: &zero, GapTarget: "deleted", GapReason: "missing-name", GapObject: "1"},
	} {
		if _, e := BrowseDirectories(ctx, r, DirectoryTreeQuery{Filter: &f}); !errors.Is(e, ErrRange) {
			t.Fatal(f, e)
		}
	}
	id := strings.Repeat("c", 64)
	filter := &DirectoryHintFilter{GapOf: &zero}
	q := DirectoryTreeQuery{Filter: filter}
	if _, e := QueryDirectoryTree(ctx, "", id, q); !errors.Is(e, ErrRange) {
		t.Fatal(e)
	}
	if _, e := QueryDirectorySnapshot(ctx, "", id, "", q); !errors.Is(e, ErrRange) {
		t.Fatal(e)
	}
	if _, e := QueryDirectoryCoverage(ctx, "", id, "", DirectoryCoverageQuery{Filter: filter}); !errors.Is(e, ErrRange) {
		t.Fatal(e)
	}
	closed, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := BrowseDirectories(closed, r, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	d.Entries[3].Display = "tampered"
	if p, e := BrowseDirectories(ctx, r, q); !errors.Is(e, ErrCorrupt) || p.Rows != 0 {
		t.Fatal(p, e)
	}
}
