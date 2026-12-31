package engine

import (
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func exampleTableSlots(n int) c.DirectoryReport {

	r := exampleLeafSlots()
	for _, p := range r.Pages[1:] {
		p.Leaf.NodeLeaves = 2
	}
	proof := func(x int64) c.DirectoryMapPage {
		return c.DirectoryMapPage{Span: c.Span{Offset: x, Length: 4096}, SHA256: strings.Repeat("9", 64)}
	}
	r.Pages[1].Node = &c.DirectoryNode{
		Free: proof(28672),
		Leaves: []c.DirectoryNodeLeaf{
			{DirectoryMapPage: proof(24576), Logical: 1<<35 + 8192, FirstHash: 1, LastHash: 0xe01, Entries: 4, Stale: 1},
			{DirectoryMapPage: proof(20480), Logical: 1<<35 + 4096, FirstHash: 0xe02, LastHash: 0xe03, Entries: 2, Stale: 1},
		}}

	for _, p := range r.Pages[1:] {
		p.Leaf.Pages = n
	}
	for i := 2; i < n; i++ {
		p := r.Pages[2]
		ref := *p.Leaf
		ref.Ordinal = i
		p.Leaf = &ref
		p.Offset = int64(8+i) * 4096
		r.Pages = append(r.Pages, p)
	}
	for i := 2040; i < n; i += 2040 {
		x := r.Pages[1].Node
		x.MoreFree = append(x.MoreFree, proof(int64(9+n+len(x.MoreFree))*4096))
	}
	return r
}

func TestDirectoryTableSlots(t *testing.T) {
	sample := exampleTableSlots
	w := c.Span{Length: 32 << 20}
	valid := func(r c.DirectoryReport, left int) bool {
		return validSlottedReport(&r, w, f.DirectoryOptions{IncludeLive: true, Limit: left})
	}
	for _, n := range []int{2039, 2040, 2041, 4080, 4081, 4096} {
		r := sample(n)
		left := len(r.Pages) + len(r.Entries) + 3 + (n-1)/2040
		if !valid(r, left) || valid(r, left-1) {
			t.Fatal("proof budget", n)
		}
	}
	if valid(sample(4097), 32768) {
		t.Fatal("page limit")
	}
	for i, change := range []func(*c.DirectoryNode){
		func(x *c.DirectoryNode) { x.MoreFree = nil },
		func(x *c.DirectoryNode) { x.MoreFree = append(x.MoreFree, x.Free) },
		func(x *c.DirectoryNode) { x.MoreFree[0] = x.Free },
		func(x *c.DirectoryNode) { x.MoreFree[0].Offset = x.Leaves[1].Offset },
		func(x *c.DirectoryNode) { x.MoreFree[0].Offset = 40960 },
		func(x *c.DirectoryNode) { x.MoreFree[0].Length-- },
		func(x *c.DirectoryNode) { x.MoreFree[0].Offset++ },
		func(x *c.DirectoryNode) { x.MoreFree[0].Offset = w.Length },
		func(x *c.DirectoryNode) { x.MoreFree[0].SHA256 = strings.Repeat("A", 64) },
		func(x *c.DirectoryNode) { x.MoreFree[0].SHA256 = "" },
	} {
		r := sample(2041)
		change(r.Pages[1].Node)
		if valid(r, 32768) {
			t.Fatal("extra table", i)
		}
	}
}
