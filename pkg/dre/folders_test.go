package dre

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestFolderIndexLimits(t *testing.T) {
	jobs := []VersionRef{{JobID: strings.Repeat("a", 64)}}
	for _, q := range []FolderQuery{{}, {Jobs: jobs, Directory: "."}, {Jobs: jobs, Directory: "../d"}, {Jobs: jobs, Directory: "a//b"}, {Jobs: jobs, Offset: 1}, {Jobs: jobs, Limit: 257}, {Jobs: jobs, Summary: true, Limit: 1}} {
		if r, e := QueryFolders(t.Context(), "missing", q); !errors.Is(e, ErrRange) || !reflect.DeepEqual(r, FolderPage{}) {
			t.Fatal(q, r, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if p, e := QueryFolders(ctx, "missing", FolderQuery{Jobs: jobs}); !errors.Is(e, context.Canceled) || !reflect.DeepEqual(p, FolderPage{}) {
		t.Fatal(p, e)
	}
	a := newFolderIndex("")
	if e := a.label("a/b", ""); !errors.Is(e, ErrCorrupt) {
		t.Fatal(e)
	}
	var r Receipt
	if e := a.whole(0, 0, &r, "mapped", false, false); e != nil {
		t.Fatal(e)
	}
	a.labelBytes = MaxInventoryLabelBytes - 1
	if e := a.label("a/file", ""); e != nil {
		t.Fatal(e)
	}
	if e := a.label("a/next", ""); e != nil {
		t.Fatal(e)
	}
	if e := a.label("b/file", ""); !errors.Is(e, ErrBudget) {
		t.Fatal(e)
	}
	if e := a.page(ctx, FolderQuery{Limit: 1}, &FolderPage{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	var b folderBucket
	if e := b.record(folderReceipt{size: math.MaxInt64}, false); e != nil {
		t.Fatal(e)
	}
	if e := b.record(folderReceipt{receipt: 1, size: 1}, false); !errors.Is(e, ErrBudget) {
		t.Fatal(e)
	}
	b.Labels = math.MaxInt64
	if e := b.record(folderReceipt{}, false); !errors.Is(e, ErrBudget) {
		t.Fatal(e)
	}
	q := FolderQuery{Directory: "a\nb"}
	key := folderToken("x", q)
	if key == folderToken("x", FolderQuery{Directory: "a"}) || key == folderToken("y", q) || key == folderToken("x", FolderQuery{Directory: q.Directory, BySize: true}) {
		t.Fatal("view token")
	}
	q.Offset, q.Limit = 90, 20
	if key != folderToken("x", q) {
		t.Fatal("paging changed token")
	}
}

func TestFolderIndexScope(t *testing.T) {
	idx := newFolderIndex("docs")
	r := Receipt{}
	r.Logical.Length = 27
	row := func(path string) f.Link {
		return f.Link{Path: path, Visibility: f.Visible, Reason: "test", Proven: true}
	}
	obj := Object{Links: []f.Link{row("docs/links/a"), row("docs/links/a"), row("docs/links/b"), row("docs/x"), row("docs2/other"), row("docs/also/x")}}
	for i := range 6 {
		x := row("docs/unconfirmed/hidden")
		switch i {
		case 0:
			x.Proven = false
		case 1:
			x.Visibility = f.Hidden
		case 2:
			x.Visibility = f.Unknown
		case 3:
			x.Reason = ""
		case 4:
			x.Original.Hex = "80"
		case 5:
			x.Path = "docs/../hidden"
		}
		obj.Links = append(obj.Links, x)
	}
	for i := range 4 {
		if e := idx.whole(i/2, i%2, &r, "mapped", i == 1, i == 3); e != nil {
			t.Fatal(e)
		}
		obj.Key.Stream = []string{"", "aux"}[i%2]
		if n, e := inventoryLabels(&obj, "docs", idx); n != 4 || e != nil {
			t.Fatal(n, e)
		}
	}
	want := FolderTotals{Whole: 4, WholeBytes: 108, Labels: 16, NamedStreams: 2, Jobs: 2, OriginalMatches: 1, SharedMapping: 1}
	if idx.subtree.FolderTotals != want || len(idx.groups) != 2 {
		t.Fatal(idx)
	}
	want.Labels = 4
	if idx.direct.FolderTotals != want || idx.groups["also"].FolderTotals != want {
		t.Fatal(idx)
	}
	want.Labels = 8
	if idx.groups["links"].FolderTotals != want {
		t.Fatal(idx)
	}
	var p FolderPage
	if e := idx.page(t.Context(), FolderQuery{Limit: 1, BySize: true}, &p); e != nil || p.Next != 1 || len(p.Items) != 1 || p.Items[0].Directory != "docs/also" {
		t.Fatal(e, p)
	}
	fmt.Println("RU04f scope", idx.subtree.Whole, idx.subtree.Labels, len(idx.groups), idx.direct.NamedStreams)
}

// Model a receipt with any subset of these paths. Build the independent
// union by counting each receipt once for each scope represented in its set.
func FuzzFolderIndex(fz *testing.F) {
	fz.Add([]byte{0, 1, 3, 15, 31, 63, 127, 255})
	fz.Add([]byte{})
	fz.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256 {
			return
		}
		names := []string{"a/x", "a/g/x", "a/g/sub/h", "a/g/z", "a/h/a", "aa/y", "z", "a/h/y"}
		idx := newFolderIndex("a")
		var totals [4]FolderTotals
		last := [4]int{-1, -1, -1, -1}
		for n, b := range data {
			var r Receipt
			r.Logical.Length = int64(b)
			if e := idx.whole(n/4, n%4, &r, "mapped", false, false); e != nil {
				t.Fatal(e)
			}
			for bit, path := range names {
				if b&(1<<bit) != 0 {
					if e := idx.label(path, ""); e != nil {
						t.Fatal(e)
					}
				}
			}
			for j, mask := range []byte{0x9f, 1, 14, 0x90} {
				v := b & mask
				if v == 0 {
					continue
				}
				k := &totals[j]
				k.Whole++
				k.WholeBytes += int64(b)
				if last[j] != n/4 {
					k.Jobs++
					last[j] = n / 4
				}
				for ; v != 0; v &= v - 1 {
					k.Labels++
				}
			}
		}
		got := [4]FolderTotals{idx.subtree.FolderTotals, idx.direct.FolderTotals}
		for i, key := range []string{"g", "h"} {
			if b := idx.groups[key]; b != nil {
				got[2+i] = b.FolderTotals
			}
		}
		if len(idx.groups) > 2 || got != totals {
			t.Fatalf("got %v, want %v", got, totals)
		}
	})
}
