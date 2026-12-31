package dre_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
)

func TestDirectoryScope(t *testing.T) {
	r := hintReport()
	// Owners 7 and 8 form a cycle. Owner 4 has competing names. Owner
	// 10 lacks a parent page. Only the numerical subtree below 6 is usable
	// within the conflicting branch.
	all, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{})
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	check := func(under, chain, name string, expected int) {
		t.Helper()
		count++
		filter := dre.DirectoryHintFilter{Under: under, Chain: chain, Name: name}
		q := dre.DirectoryTreeQuery{Filter: &filter}
		part, e := dre.BrowseDirectories(t.Context(), r, q)
		if e != nil || part.Rows != expected || part.SourceRows == nil || *part.SourceRows != all.Rows {
			t.Fatal(filter, e, part)
		}
		for _, row := range part.Entries {
			found := false
			for _, old := range all.Entries {
				if reflect.DeepEqual(old, row) {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("changed evidence", row)
			}
		}
	}
	check("6", "detached", "wanted", 1)
	check("4", "", "", 0)
	check("7", "", "", 0)
	check("8", "", "", 0)
	check("10", "detached", "wanted", 1)
	check("11", "", "", 0)
	check("2", "rooted", "", 4)
	check("2", "gapped", "", 0)
	check("", "detached", "wanted", 3)
	check("2", "", "wanted", 0)
	check("6", "", "", 2)
	for _, f := range []dre.DirectoryHintFilter{{Under: "."}, {Under: "x/y"}, {Chain: "confirmed"}, {Chain: "gapped "}} {
		if _, e := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Filter: &f}); !errors.Is(e, dre.ErrRange) {
			t.Fatal(f, e)
		}
	}
	// Conflicting page references must not disappear after filtering,
	// nor can unrelated corrupt observations escape validation.
	q := dre.DirectoryTreeQuery{Filter: &dre.DirectoryHintFilter{Under: "6"}}
	r.Directories.Entries[8].Display = "corrupt"
	if z, e := dre.BrowseDirectories(t.Context(), r, q); !errors.Is(e, dre.ErrCorrupt) || !reflect.DeepEqual(z, dre.DirectoryTreePage{}) {
		t.Fatal(z, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := dre.BrowseDirectories(ctx, r, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	fmt.Println("RU04g diagnostic", count, 4)
}

func TestDirectoryScopeDepth(t *testing.T) {
	d := &dre.DirectoryReport{}
	for i := range 131 {
		d.Pages = append(d.Pages, dre.DirectoryPage{Owner: strconv.Itoa(i), Parent: strconv.Itoa(max(i-1, 0)), State: "active"})
	}
	for _, c := range []struct {
		object, under, chain string
		n                    int
	}{
		{"0", "0", "rooted", 0}, {"1", "0", "gapped", 1}, {"128", "0", "gapped", 1},
		{"129", "0", "detached", 0}, {"129", "1", "detached", 1}, {"130", "1", "detached", 0}, {"130", "2", "detached", 1},
	} {
		f := dre.DirectoryHintFilter{Object: c.object, Under: c.under, Chain: c.chain}
		p, e := dre.BrowseDirectories(t.Context(), dre.Report{Directories: d}, dre.DirectoryTreeQuery{Filter: &f})
		if e != nil || p.Rows != c.n {
			t.Fatal(c, e, p)
		}
	}
	fmt.Println("RU04g parents", len(d.Pages), 7)
}

// Use a second, integer-only parent walk as the reference for these
// acyclic trees. All directory pages below 0 lack names.
func FuzzDirectoryScope(fz *testing.F) {
	fz.Add([]byte{0, 1, 2, 3, 1}, uint8(1), uint8(0))
	fz.Add([]byte{4, 2, 3, 4}, uint8(2), uint8(4))
	fz.Fuzz(func(t *testing.T, data []byte, target, mode uint8) {
		if len(data) > 32 {
			return
		}
		parents := []int{0}
		d := &dre.DirectoryReport{Pages: []dre.DirectoryPage{{Owner: "0", Parent: "0", State: "active"}}}
		for i, b := range data {
			parent := int(b) % (i + 1)
			parents = append(parents, parent)
			d.Pages = append(d.Pages, dre.DirectoryPage{Owner: strconv.Itoa(i + 1), Parent: strconv.Itoa(parent), State: "released"})
		}
		id := int(target) % (len(parents) + 1)
		f := dre.DirectoryHintFilter{Under: strconv.Itoa(id), Chain: []string{"", "rooted", "gapped", "detached"}[mode%4]}
		result, e := dre.BrowseDirectories(t.Context(), dre.Report{Directories: d}, dre.DirectoryTreeQuery{Filter: &f})
		if e != nil || result.SourceRows == nil || *result.SourceRows != len(parents) {
			t.Fatal(result, e)
		}
		want := map[string]bool{}
		if f.Chain == "" || f.Chain == "gapped" {
			for i := 1; i < len(parents); i++ {
				for j := i; j > 0; j = parents[j] {
					if parents[j] == id {
						want[strconv.Itoa(i)] = true
						break
					}
				}
			}
		}
		if len(want) != result.Rows || result.Rows != len(result.Entries) {
			t.Fatal(want, result)
		}
		for _, row := range result.Entries {
			if !want[row.Object] || row.Detached || row.NameSource != "generated" {
				t.Fatal(want, row)
			}
			delete(want, row.Object)
		}
	})
}
