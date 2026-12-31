package dre

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Generate the report outside benchmark timing. Paths omit the root
// component. Each folder and each unpadded file name occupies ten bytes.
func nestedWalkReport(count, pad int) Report {
	d := &DirectoryReport{Pages: []DirectoryPage{{Owner: "0", Parent: "0", State: "active", Generation: "1"}}}
	for i := 1; i <= 96; i++ {
		obj := strconv.Itoa(i)
		d.Pages = append(d.Pages, DirectoryPage{Owner: obj, Parent: strconv.Itoa(i - 1), State: "active", Generation: "1"})
		x := entryExample(i-1, obj, "directory", fmt.Sprintf("folder-%03d", i))
		x.Target = "allocated"
		d.Entries = append(d.Entries, x)
	}
	for i := 0; i < count; i++ {
		s := fmt.Sprintf("item-%05d", i)
		if i < pad {
			s += "x"
		}
		d.Entries = append(d.Entries, entryExample(96, strconv.Itoa(i+100000), "file", s))
	}
	return Report{Directories: d}
}

func TestDirectoryWalk(t *testing.T) {
	r := nestedWalkReport(24000, 0)
	ctx := t.Context()
	s, err := BrowseDirectories(ctx, r, DirectoryTreeQuery{Summary: true})
	if err != nil || s.Rows != 24097 || s.FileNames != 24000 || s.Directories != 97 || s.DistinctNames != 24096 || s.Generated != 0 || s.Detached != 0 || s.Entries != nil || s.Next != 0 {
		t.Fatal(s, err)
	}
	var buf strings.Builder
	for i := 1; i <= 96; i++ {
		fmt.Fprintf(&buf, "folder-%03d/", i)
	}
	want := buf.String() + "item-23999"
	f := &DirectoryHintFilter{Name: "item-23999", FolderContains: "der-025", Under: "88", Chain: "rooted"}
	q := DirectoryTreeQuery{Filter: f, Limit: 1}
	p, err := BrowseDirectories(ctx, r, q)
	if err != nil || p.Rows != 1 || p.Next != 0 || p.SourceRows == nil || *p.SourceRows != s.Rows || len(p.Entries) != 1 || p.Entries[0].DisplayPath != want {
		t.Fatal(p, err)
	}
	last := len(r.Directories.Entries) - 1
	d, err := explainDirectoryEntry(ctx, r, last)
	if err != nil || d.DisplayPath != want || len(d.Ancestors) != 97 || d.Stop != "root" {
		t.Fatal(d.DisplayPath, len(d.Ancestors), err)
	}
	a, err := directoryBatch(ctx, r, "check", []int{last, 96, 0})
	if err != nil || len(a.Items) != 3 || len(a.Ancestors) != 97 || a.Items[0].DisplayPath != want || a.Items[1].DisplayPath != buf.String()+"item-00000" || a.Items[2].DisplayPath != "folder-001" {
		t.Fatal(err, len(a.Items), len(a.Ancestors))
	}
	c, err := summarizeDirectoryCoverage(ctx, r, "check", DirectoryCoverageQuery{})
	if err != nil || c.Names != 24096 || c.WithoutName != 1 || c.GapGroups != 0 || c.Observations != 24096 {
		t.Fatal(c, err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = BrowseDirectories(stopped, r, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	fmt.Println("IO01h names", s.FileNames, s.Directories, len(want), len(d.Ancestors), c.GapGroups)
}

func TestDirectoryWalkBudget(t *testing.T) {
	ctx := t.Context()
	left := (32 << 20) - 1
	for i := 1; i <= 96; i++ {
		left -= 11*i - 1
	}
	const width = 11*96 + 10
	r := nestedWalkReport(left/width, left%width)
	q := DirectoryTreeQuery{Filter: &DirectoryHintFilter{Name: "folder-001"}}
	s, err := BrowseDirectories(ctx, r, q)
	if err != nil || s.Rows != 1 || s.Entries[0].DisplayPath != "folder-001" {
		t.Fatal(s, err)
	}
	if _, err = explainDirectoryEntry(ctx, r, 0); err != nil {
		t.Fatal(err)
	}
	// Looking up the fully named first component has no gap. Its
	// extra lookup cannot charge a second time or skip distant rows.
	zero := 0
	anchored := DirectoryTreeQuery{Filter: &DirectoryHintFilter{GapOf: &zero}}
	if page, e := BrowseDirectories(ctx, r, anchored); e != nil || page.Rows != 0 {
		t.Fatal(page.Rows, e)
	}
	// Cross the limit on a row that none of these callers wants to see.
	d := r.Directories
	last := len(d.Entries) - 1
	x := d.Entries[last]
	d.Entries[last] = entryExample(x.Page, x.Object, x.Kind, x.Display+"z")
	for _, query := range []DirectoryTreeQuery{q, anchored, {Summary: true}, {Offset: 40000}} {
		page, err := BrowseDirectories(ctx, r, query)
		if !errors.Is(err, ErrBudget) || !reflect.DeepEqual(page, DirectoryTreePage{}) {
			t.Fatal(err, page.Rows)
		}
	}
	if x, err := explainDirectoryEntry(ctx, r, 0); !errors.Is(err, ErrBudget) || x.DisplayPath != "" {
		t.Fatal(x, err)
	}
	if x, err := directoryBatch(ctx, r, "check", []int{0, 2}); !errors.Is(err, ErrBudget) || len(x.Items) != 0 {
		t.Fatal(x, err)
	}
	if x, err := summarizeDirectoryCoverage(ctx, r, "check", DirectoryCoverageQuery{Filter: q.Filter}); !errors.Is(err, ErrBudget) || x.Names != 0 {
		t.Fatal(x, err)
	}
	fmt.Println("IO01h budget", len(d.Entries)-96, left%width, 32<<20, (32<<20)+1)
}

func BenchmarkDirectoryWalk(b *testing.B) {
	r := nestedWalkReport(24000, 0)
	ctx := b.Context()
	q := DirectoryTreeQuery{Filter: &DirectoryHintFilter{Name: "item-23999"}, Limit: 1}
	for _, kind := range []string{"summary", "coverage", "entry", "filter"} {
		b.Run(kind, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var err error
				switch kind {
				case "summary":
					_, err = BrowseDirectories(ctx, r, DirectoryTreeQuery{Summary: true})
				case "coverage":
					_, err = summarizeDirectoryCoverage(ctx, r, "check", DirectoryCoverageQuery{})
				case "entry":
					_, err = explainDirectoryEntry(ctx, r, len(r.Directories.Entries)-1)
				case "filter":
					_, err = BrowseDirectories(ctx, r, q)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
