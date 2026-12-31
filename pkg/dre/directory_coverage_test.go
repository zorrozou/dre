package dre

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestDirectoryCoverage(t *testing.T) {
	d := &DirectoryReport{Suppressed: 101, Unmatched: 3}
	r := Report{Directories: d}
	add := func(id, parent string) {
		d.Pages = append(d.Pages, DirectoryPage{Owner: id, Parent: parent, State: "active", Generation: "1"})
	}
	add("1", "1")
	add("2", "1")
	add("3", "2")
	add("4", "10")
	add("5", "6")
	add("6", "5")
	add("7", "")
	add("8", "1")
	file := func(i int, s string) DirectoryEntry { return entryExample(i, "20", "file", s) }
	d.Entries = []DirectoryEntry{file(2, "a"), file(2, "a"), file(2, "b"), file(1, "c"), file(3, "d"), file(4, "e"), file(6, "f"),
		entryExample(0, "8", "directory", "first"), entryExample(0, "8", "directory", "second"), file(7, "g"), file(0, "h")}
	d.Entries[1].Evidence = "slack"
	d.Entries[10].Target = "allocated"
	call := func(f *DirectoryHintFilter, limit int) DirectoryCoverage {
		t.Helper()
		q := DirectoryCoverageQuery{Filter: f, Limit: limit}
		result, err := summarizeDirectoryCoverage(t.Context(), r, "test", q)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	got := call(nil, 32)
	if got.Names != 10 || got.Observations != 11 || got.WithoutName != 8 || got.MatchedRows != 18 || got.GapGroups != 6 || len(got.Gaps) != 6 || got.ReportSuppressed != 101 || got.ReportUnmatched != 3 || !got.DiagnosticOnly {
		t.Fatal(got)
	}
	if want := []DirectoryNameCount{
		{"allocated", "file", 1, 1, 1, 0, 0},
		{"deleted", "directory", 2, 2, 2, 0, 0},
		{"deleted", "file", 7, 8, 0, 3, 4},
	}; !reflect.DeepEqual(got.Groups, want) {
		t.Fatal(got.Groups)
	}
	if want := []DirectoryGap{
		{"deleted", "missing-name", "3", 2, 3, 0},
		{"deleted", "conflict", "8", 1, 1, 9},
		{"deleted", "cycle", "5", 1, 1, 5},
		{"deleted", "missing-name", "2", 1, 1, 3},
		{"deleted", "missing-owner", "10", 1, 1, 4},
		{"deleted", "missing-parent", "7", 1, 1, 6},
	}; !reflect.DeepEqual(got.Gaps, want) {
		t.Fatal(got.Gaps)
	}
	for i := 0; i <= 6; i++ {
		x := call(nil, i)
		if x.GapGroups != 6 || len(x.Gaps) != i || i > 0 && !reflect.DeepEqual(x.Gaps, got.Gaps[:i]) {
			t.Fatal(i, x)
		}
	}
	one := call(&DirectoryHintFilter{Evidence: "slack"}, 1)
	if one.Names != 1 || one.Observations != 2 || one.Gaps[0].ExampleRef != 1 || one.WithoutName != 0 {
		t.Fatal(one)
	}
	if x := call(&DirectoryHintFilter{NameSource: "generated"}, 3); x.Names != 0 || x.WithoutName != 6 || x.GapGroups != 0 {
		t.Fatal(x)
	}
	if x := call(&DirectoryHintFilter{Name: "absent"}, 3); x.MatchedRows != 0 || x.Names != 0 || x.ReportSuppressed != 101 || x.GapGroups != 0 {
		t.Fatal(x)
	}
	d.Entries[10].Display = "changed"
	if x, err := summarizeDirectoryCoverage(t.Context(), r, "test", DirectoryCoverageQuery{Filter: &DirectoryHintFilter{Name: "a"}}); !errors.Is(err, ErrCorrupt) || !reflect.DeepEqual(x, DirectoryCoverage{}) {
		t.Fatal(x, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := QueryDirectoryCoverage(ctx, "", "", "", DirectoryCoverageQuery{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, n := range []int{-1, 33} {
		if _, err := QueryDirectoryCoverage(t.Context(), "", strings.Repeat("a", 64), "", DirectoryCoverageQuery{Limit: n}); !errors.Is(err, ErrRange) {
			t.Fatal(err)
		}
	}
}

func TestDirectoryCoverageLimits(t *testing.T) {
	for _, wide := range []bool{false, true} {
		d := &DirectoryReport{}
		for i := range 130 {
			d.Pages = append(d.Pages, DirectoryPage{Owner: strconv.Itoa(i), Parent: strconv.Itoa(max(0, i-1)), State: "active"})
			if wide && i > 0 {
				d.Entries = append(d.Entries, entryExample(i-1, strconv.Itoa(i), "directory", strings.Repeat("a", 255)))
			}
		}
		d.Entries = append(d.Entries, entryExample(129, "200", "file", "item"))
		x, e := summarizeDirectoryCoverage(t.Context(), Report{Directories: d}, "test", DirectoryCoverageQuery{Filter: &DirectoryHintFilter{Kind: "file"}, Limit: 2})
		if e != nil || x.Names != 1 || x.Groups[0].Detached != 1 || x.GapGroups != 1 {
			t.Fatal(x, e)
		}
		checkGapGroup(t, Report{Directories: d}, DirectoryHintFilter{Kind: "file"}, x.Gaps[0], []int{len(d.Entries) - 1})
		if wide {
			if x.Gaps[0].Reason != "length" || x.Gaps[0].Object != "114" {
				t.Fatal(x)
			}
		} else if x.Gaps[0].Reason != "depth" || x.Gaps[0].Object != "1" {
			t.Fatal(x)
		}
	}
}

func FuzzDirectoryCoverage(f *testing.F) {
	f.Add([]byte{0, 1, 1, 2, 3, 3})
	f.Add([]byte{2, 1, 9, 0, 1, 3})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 || len(data) > 28 {
			return
		}
		d := &DirectoryReport{Pages: []DirectoryPage{{Owner: "0", Parent: "0", State: "active"}}}
		for i, v := range data {
			d.Pages = append(d.Pages, DirectoryPage{Owner: strconv.Itoa(i + 1), Parent: strconv.Itoa(int(v) % (len(data) + 2)), State: "released"})
			d.Entries = append(d.Entries, entryExample(i+1, "101", "file", "item"))
		}
		r := Report{Directories: d}
		x, e := summarizeDirectoryCoverage(t.Context(), r, "test", DirectoryCoverageQuery{Limit: 32})
		if e != nil || x.Names != len(data) || x.Observations != len(data) || len(x.Groups) != 1 {
			t.Fatal(x, e)
		}
		type gap struct {
			reason string
			id     int
		}
		counts := map[gap]int{}
		matched := map[gap][]int{}
		var dis int
		for i := range data {
			seen := map[int]bool{}
			for j := i + 1; ; {
				if j == 0 {
					counts[gap{"missing-name", i + 1}]++
					matched[gap{"missing-name", i + 1}] = append(matched[gap{"missing-name", i + 1}], i)
					break
				}
				if j > len(data) {
					counts[gap{"missing-owner", j}]++
					matched[gap{"missing-owner", j}] = append(matched[gap{"missing-owner", j}], i)
					dis++
					break
				}
				if seen[j] {
					counts[gap{"cycle", j}]++
					matched[gap{"cycle", j}] = append(matched[gap{"cycle", j}], i)
					dis++
					break
				}
				seen[j] = true
				j = int(data[j-1]) % (len(data) + 2)
			}
		}
		if x.Groups[0].Detached != dis || x.Groups[0].Gapped != len(data)-dis || len(x.Gaps) != len(counts) {
			t.Fatal(counts, x)
		}
		for ix, v := range x.Gaps {
			n, err := strconv.Atoi(v.Object)
			if err != nil || counts[gap{v.Reason, n}] != v.Names {
				t.Fatal(counts, v)
			}
			if ix == int(data[0])%len(x.Gaps) {
				checkGapGroup(t, r, DirectoryHintFilter{}, v, matched[gap{v.Reason, n}])
			}
			delete(counts, gap{v.Reason, n})
		}
		if len(counts) != 0 {
			t.Fatal(counts)
		}
	})
}
