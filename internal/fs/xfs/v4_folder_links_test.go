package xfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func linkCatalog() *v4Catalog {
	v := newV4FolderLinks([]v4DirectoryRef{{number: 1}, {number: 9}, {number: 10}, {number: 11}, {number: 12}})
	d := &disk{geometry: geometry{root: 1, ftype: true}}
	r := &f.DirectoryReport{Suppressed: 40000, Issues: []f.Finding{{Reason: "initial"}}, Pages: []f.DirectoryPage{
		{Owner: "9", Parent: "1", State: "active", Kind: "leaf-data", Span: f.Span{Offset: 8192, Length: 4096}},
		{Owner: "10", Parent: "9", State: "active"},
		{Owner: "11", Parent: "9", State: "active"},
		{Owner: "12", Parent: "1", State: "active"},
	}}
	return &v4Catalog{d: d, options: f.DirectoryOptions{IncludeLive: true, Limit: 32768}, links: v, report: r}
}

func gatherLinks(c *v4Catalog, entries ...entry) {
	m := map[string]v4FolderLink{}
	c.links.collect(c.d, 0, c.report.Pages[0], entries, m)
	c.links.stage("9", 0, 40000, m)
}

func TestV4FolderLinks(t *testing.T) {
	a := entry{number: 10, name: "north", kind: 2, slot: 20}
	b := entry{number: 11, name: "south", kind: 0, slot: 10}
	x := entry{number: 12, name: "other", kind: 2, slot: 30}
	y := entry{number: 13, name: "unknown", kind: 2, slot: 40}
	z := entry{number: 1, name: "root", kind: 2, slot: 50}
	c := linkCatalog()
	gatherLinks(c, a, b, x, y, z)
	if len(c.links.pending) != 3 {
		t.Fatal(c.links.pending)
	}
	if e := c.includeFolderLinks(t.Context(), 2); e != nil {
		t.Fatal(e)
	}
	rows := c.report.Entries
	if len(rows) != 2 || rows[0].Display != "south" || rows[1].Display != "north" || rows[0].Kind != "directory" || rows[0].Offset != 8272 || rows[1].Offset != 8352 || *rows[1].Slot.TagOffset != 8352 || c.report.Suppressed != 39998 {
		t.Fatal(rows)
	}
	if !strings.Contains(c.report.Issues[0].Reason, "39998 live names withheld") {
		t.Fatal(c.report.Issues)
	}
	for i := range 13 {
		c = linkCatalog()
		bad := a
		switch i {
		case 0:
			c.options.IncludeLive = false
		case 1:
			c.options.Limit = 6 // four pages and two mapping pages already consumed
		case 2:
			c.report.Pages[1].Parent = "7"
		case 3:
			c.report.Pages[1].State = "released"
		case 4:
			c.report.Pages = append(c.report.Pages, f.DirectoryPage{Owner: "10", Parent: "7", State: "active"})
		case 5:
			c.report.Entries = []f.DirectoryEntry{{Object: "10", Target: "allocated"}}
		case 6:
			bad.kind = 1
		case 7:
			bad.name = ".."
		case 8:
			c.report.Issues = nil
		case 9:
			c.report.Volume = strings.Repeat("x", 10<<20)
		case 10:
			gatherLinks(c, a)
		case 11:
			c.report.Pages = c.report.Pages[:1]
		case 12:
			bad.number = c.d.root
		}
		gatherLinks(c, bad)
		snapshot, _ := json.Marshal(c.report)
		if err := c.includeFolderLinks(t.Context(), 2); err != nil {
			t.Fatal(i, err)
		}
		after, _ := json.Marshal(c.report)
		if !reflect.DeepEqual(after, snapshot) {
			t.Fatal("unexpected optional change", i)
		}
	}
	c = linkCatalog()
	gatherLinks(c, a, a, b)
	if e := c.includeFolderLinks(t.Context(), 0); e != nil || len(c.report.Entries) != 1 || c.report.Entries[0].Object != "11" {
		t.Fatal(e, c.report.Entries)
	}
	c = linkCatalog()
	gatherLinks(c, a, b)
	c.options.Limit = 7
	if e := c.includeFolderLinks(t.Context(), 2); e != nil || len(c.report.Entries) != 0 {
		t.Fatal("partial optional batch", e)
	}
	c.options.Limit = 8
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := c.includeFolderLinks(ctx, 2); !errors.Is(e, context.Canceled) || len(c.report.Entries) != 0 {
		t.Fatal(e)
	}
	if e := c.includeFolderLinks(t.Context(), 2); e != nil || len(c.report.Entries) != 2 {
		t.Fatal(e)
	}
	fmt.Println("XF07z scope", len(rows), 13, 2)
}

func FuzzV4FolderLinks(fz *testing.F) {
	fz.Add([]byte{10, 11, 12, 10, 12})
	fz.Add([]byte{10, 11})
	fz.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 48 {
			return
		}
		c := linkCatalog()
		var list []entry
		want := map[string]int{}
		for i, n := range raw {
			target := uint64(n%6 + 8)
			e := entry{number: target, name: fmt.Sprintf("item%d", i), slot: uint32(6 + 4*i), kind: (n >> 4) & 3}
			list = append(list, e)
			if target == 10 || target == 11 {
				v := v4ID(target)
				want[v]++
				if e.kind == 1 || e.kind == 3 {
					want[v]++
				}
			}
		}
		gatherLinks(c, list...)
		if e := c.includeFolderLinks(t.Context(), 0); e != nil {
			t.Fatal(e)
		}
		prev := int64(-1)
		for _, item := range c.report.Entries {
			if want[item.Object] != 1 || item.Offset <= prev || item.Kind != "directory" || item.Evidence != "row" {
				t.Fatal(raw, item)
			}
			delete(want, item.Object)
			prev = item.Offset
		}
		for k, n := range want {
			if n == 1 {
				t.Fatal("lost", k, raw)
			}
		}
		if c.report.Suppressed != 40000-int64(len(c.report.Entries)) {
			t.Fatal(c.report.Suppressed)
		}
	})
}
