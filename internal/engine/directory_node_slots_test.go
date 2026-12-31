package engine

import (
	"fmt"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestDirectoryNodeSlots(t *testing.T) {
	w := c.Span{Length: 32768}
	opt := f.DirectoryOptions{IncludeLive: true, Limit: 11}
	sample := func() c.DirectoryReport {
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
		return r
	}
	ok := func(r c.DirectoryReport) bool { return validSlottedReport(&r, w, opt) }
	if !ok(sample()) {
		t.Fatal("out of order physical leaves")
	}
	opt.Limit--
	if ok(sample()) {
		t.Fatal("ignored free table")
	}
	opt.Limit = 128
	type mutate func(*c.DirectoryPage, *c.DirectoryNode, *c.DirectoryNodeLeaf)
	cases := []mutate{
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { p.Node = nil },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { p.Leaf.NodeLeaves = 0 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { p.Leaf.NodeLeaves = -1 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { p.Leaf.NodeLeaves = 65 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { x.Leaves = x.Leaves[:1] },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) {
			x.Free.Offset = p.Leaf.Index.Offset
		},
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { x.Free.Length-- },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { x.Free.Offset++ },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { x.Free.SHA256 = "wrong" },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Offset = x.Free.Offset },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) {
			b.Offset = x.Leaves[0].Offset + 1024
		},
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Offset = 32768 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Offset = 0 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Offset = 4096 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) {
			b.SHA256 = strings.Repeat("A", 64)
		},
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Logical = x.Leaves[0].Logical },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Logical++ },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Logical = 1 << 35 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Logical = 1 << 36 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Entries = 0 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Entries = 514 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Stale = -1 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Stale = 3 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Entries++ },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.Stale++ },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.FirstHash = 0xdff },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.LastHash = b.FirstHash - 1 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.FirstHash++ },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) { b.LastHash-- },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeLeaf) {
			b.Stale = 0
			x.Leaves[0].Stale = 2
		},
	}
	for i, change := range cases {
		a := sample()
		p := &a.Pages[1]
		change(p, p.Node, &p.Node.Leaves[1])
		if ok(a) {
			t.Fatal("accepted", i)
		}
	}
	for _, i := range []int{0, 2} {
		a := sample()
		a.Pages[i].Node = a.Pages[1].Node
		if ok(a) {
			t.Fatal("attached proof on page", i)
		}
	}
	r := sample()
	r.Pages[1].Node.Leaves[1].FirstHash = 0xe01
	if !ok(r) {
		t.Fatal("valid equal boundary")
	}
	fmt.Println("XF07x reports", len(cases)+2, "budget", 1)
}
