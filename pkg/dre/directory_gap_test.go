package dre

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func checkGapGroup(t *testing.T, r Report, filter DirectoryHintFilter, g DirectoryGap, want []int) {
	t.Helper()
	byRef := filter
	filter.GapTarget, filter.GapReason, filter.GapObject = g.Target, g.Reason, g.Object
	q := DirectoryTreeQuery{Filter: &filter}
	p, err := BrowseDirectories(t.Context(), r, q)
	if err != nil || p.Rows != g.Names || p.DistinctNames != g.Names || len(p.Entries) != g.Names || p.Observations != g.Observations || p.SourceRows == nil {
		t.Fatal(g, err, p)
	}
	support := map[int]bool{}
	for _, x := range p.Entries {
		for _, id := range x.EntryRefs {
			if support[id] || r.Directories.Entries[id].Target != g.Target {
				t.Fatal(g, id)
			}
			support[id] = true
		}
	}
	if len(support) != len(want) || !support[g.ExampleRef] {
		t.Fatal(g, support, want)
	}
	for _, id := range want {
		if !support[id] {
			t.Fatal(g, id)
		}
	}
	c, err := summarizeDirectoryCoverage(t.Context(), r, "test", DirectoryCoverageQuery{Filter: &filter, Limit: 32})
	if err != nil || !reflect.DeepEqual(c.Gaps, []DirectoryGap{g}) || c.GapGroups != 1 || c.WithoutName != 0 || c.Names != g.Names || c.Observations != g.Observations {
		t.Fatal(g, c, err)
	}
	// Select another observation of the same group when available.
	ref := want[len(want)-1]
	byRef.GapOf = &ref
	linked, err := BrowseDirectories(t.Context(), r, DirectoryTreeQuery{Filter: &byRef})
	if err != nil || !reflect.DeepEqual(linked, p) {
		t.Fatal(ref, linked, p, err)
	}
	counts, err := summarizeDirectoryCoverage(t.Context(), r, "test", DirectoryCoverageQuery{Filter: &byRef, Limit: 32})
	if err != nil || !reflect.DeepEqual(counts, c) {
		t.Fatal(ref, counts, c, err)
	}
}

func TestDirectoryGapScope(t *testing.T) {
	d := &DirectoryReport{}
	r := Report{Directories: d}
	for i, p := range []string{"0", "0", "1", "9", "5", "4", "", "0"} {
		d.Pages = append(d.Pages, DirectoryPage{Owner: strconv.Itoa(i), Parent: p, State: "active"})
	}
	put := func(page int, object, kind, name string) {
		d.Entries = append(d.Entries, entryExample(page, object, kind, name))
	}
	put(1, "20", "file", "item")
	put(1, "20", "file", "item")
	d.Entries[1].Evidence = "slack"
	put(1, "20", "file", "item")
	d.Entries[2].Target = "allocated"
	put(2, "21", "file", "other")
	put(1, "10", "directory", "child")
	d.Pages = append(d.Pages, DirectoryPage{Owner: "10", Parent: "1", State: "released"})
	put(8, "22", "file", "child-leaf")
	put(3, "23", "file", "orphan")
	put(4, "24", "file", "cycle-a")
	put(5, "25", "file", "cycle-b")
	put(6, "26", "file", "unknown")
	put(0, "7", "directory", "alias-a")
	put(0, "7", "directory", "alias-b")
	put(7, "27", "file", "conflict")
	put(0, "28", "file", "[directory-1]")
	all := []struct {
		gap  DirectoryGap
		refs []int
	}{
		{DirectoryGap{"deleted", "missing-name", "1", 3, 4, 0}, []int{0, 1, 4, 5}},
		{DirectoryGap{"allocated", "missing-name", "1", 1, 1, 2}, []int{2}},
		{DirectoryGap{"deleted", "missing-name", "2", 1, 1, 3}, []int{3}},
		{DirectoryGap{"deleted", "missing-owner", "9", 1, 1, 6}, []int{6}},
		{DirectoryGap{"deleted", "cycle", "4", 1, 1, 7}, []int{7}},
		{DirectoryGap{"deleted", "cycle", "5", 1, 1, 8}, []int{8}},
		{DirectoryGap{"deleted", "missing-parent", "6", 1, 1, 9}, []int{9}},
		{DirectoryGap{"deleted", "conflict", "7", 1, 1, 12}, []int{12}},
	}
	for _, v := range all {
		checkGapGroup(t, r, DirectoryHintFilter{}, v.gap, v.refs)
	}
	checkGapGroup(t, r, DirectoryHintFilter{Evidence: "slack"}, DirectoryGap{"deleted", "missing-name", "1", 1, 2, 1}, []int{0, 1})
	checkGapGroup(t, r, DirectoryHintFilter{State: "released", Kind: "directory"}, DirectoryGap{"deleted", "missing-name", "1", 1, 1, 4}, []int{4})
	for _, f := range []DirectoryHintFilter{
		{GapTarget: "deleted", GapReason: "missing-parent", GapObject: "1"},
		{GapTarget: "allocated", GapReason: "cycle", GapObject: "4"},
		{GapTarget: "deleted", GapReason: "missing-name", GapObject: "1", Parent: "2"},
		{GapTarget: "deleted", GapReason: "cycle", GapObject: "4", Under: "4"},
	} {
		x, err := BrowseDirectories(t.Context(), r, DirectoryTreeQuery{Filter: &f})
		if err != nil || x.Rows != 0 || x.SourceRows == nil || *x.SourceRows == 0 {
			t.Fatal(x, err)
		}
	}
	// A corrupt observation outside the selected group still fails all queries.
	d.Entries[len(d.Entries)-1].Display = "substitution"
	f := &DirectoryHintFilter{GapTarget: "deleted", GapReason: "missing-name", GapObject: "1"}
	if x, err := BrowseDirectories(t.Context(), r, DirectoryTreeQuery{Filter: f}); !errors.Is(err, ErrCorrupt) || x.Rows != 0 {
		t.Fatal(x, err)
	}
}

func TestDirectoryGapValidation(t *testing.T) {
	r := Report{Directories: &DirectoryReport{}}
	for _, a := range []string{"", "deleted", "active"} {
		for _, b := range []string{"", "missing-name", "root"} {
			for _, c := range []string{"", "012", "a/b", strings.Repeat("x", 129)} {
				f := &DirectoryHintFilter{GapTarget: a, GapReason: b, GapObject: c}
				_, err := BrowseDirectories(t.Context(), r, DirectoryTreeQuery{Filter: f})
				if a == "deleted" && b == "missing-name" && c == "012" {
					if err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(err, ErrRange) {
					t.Fatal(f, err)
				}
			}
		}
	}
	ctx := t.Context()
	id := strings.Repeat("a", 64)
	f := &DirectoryHintFilter{GapTarget: "deleted", GapReason: "missing-name", GapObject: "1"}
	q := DirectoryTreeQuery{Filter: f}
	if _, err := QueryDirectoryTree(ctx, "", id, q); !errors.Is(err, ErrRange) {
		t.Fatal(err)
	}
	if _, err := QueryDirectorySnapshot(ctx, "", id, "", q); !errors.Is(err, ErrRange) {
		t.Fatal(err)
	}
	if _, err := QueryDirectoryCoverage(ctx, "", id, "", DirectoryCoverageQuery{Filter: f}); !errors.Is(err, ErrRange) {
		t.Fatal(err)
	}
	closed, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := QueryDirectorySnapshot(closed, "", id, "", q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
