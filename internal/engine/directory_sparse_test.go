package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestDirectorySparse(t *testing.T) {
	valid := func(r c.DirectoryReport, limit int) bool {
		return validSlottedReport(&r, c.Span{Length: 32 << 20}, f.DirectoryOptions{IncludeLive: true, Limit: limit})
	}
	sparse := func(r c.DirectoryReport, n int) c.DirectoryReport {
		for _, p := range r.Pages[1:] {
			p.Leaf.LogicalPages = n
		}
		r.Pages[len(r.Pages)-1].Leaf.Ordinal = n - 1
		return r
	}
	if !valid(sparse(exampleLeafSlots(), 256), 8) || valid(sparse(exampleLeafSlots(), 257), 8) {
		t.Fatal("single leaf ceiling")
	}
	for _, n := range []int{-1, 0, 1, 2, 3, 80, 256, 257, 4097} {
		r := sparse(exampleLeafSlots(), n)
		r.Pages[2].Leaf.Ordinal = 3
		if valid(r, 8) {
			t.Fatal("logical count", n)
		}
	}
	r := sparse(exampleTableSlots(3), 2041)
	if valid(r, 32) {
		t.Fatal("missing second table")
	}
	x := r.Pages[1].Node
	extra := x.Free
	extra.Offset = 65536
	x.MoreFree = []c.DirectoryMapPage{extra}
	if !valid(r, 13) || valid(r, 12) {
		t.Fatal("table count from logical span")
	}
	for _, i := range []int{-1, 0, 2040, 2041, 4096} {
		r.Pages[2].Leaf.Ordinal = i
		if valid(r, 32) {
			t.Fatal("out of order", i)
		}
	}
	r.Pages[2].Leaf.Ordinal = 2
	r.Pages[2].Leaf.LogicalPages = 2040
	if valid(r, 32) {
		t.Fatal("mixed counts")
	}
	r = sparse(r, 4096)
	last := extra
	last.Offset += 4096
	x.MoreFree = append(x.MoreFree, last)
	if valid(r, 32) {
		t.Fatal("empty interior table")
	}
	r.Pages[2].Leaf.Ordinal = 2040
	if !valid(r, 32) {
		t.Fatal("three occupied tables")
	}
	if valid(sparse(r, 4097), 32) {
		t.Fatal("oversized logical span")
	}
	r = sparse(r, 4096)
	r.Pages[2].Leaf = nil
	if valid(r, 32) {
		t.Fatal("no previous page")
	}
}
