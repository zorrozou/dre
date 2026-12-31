package engine

import (
	"fmt"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestDirectoryNodeBranches(t *testing.T) {
	w := c.Span{Length: 40960}
	opt := f.DirectoryOptions{IncludeLive: true, Limit: 13}
	sample := func() c.DirectoryReport {
		r := exampleLeafSlots()
		for _, p := range r.Pages[1:] {
			p.Leaf.NodeLeaves = 2
			p.Leaf.NodeBranches = 2
		}
		proof := func(x int64) c.DirectoryMapPage {
			return c.DirectoryMapPage{Span: c.Span{Offset: x, Length: 4096}, SHA256: strings.Repeat("9", 64)}
		}
		r.Pages[1].Node = &c.DirectoryNode{
			Free: proof(28672),
			Branches: []c.DirectoryNodeBranch{
				{DirectoryMapPage: proof(36864), Logical: 1<<35 + 20480, Leaves: 1, LastHash: 0xe01},
				{DirectoryMapPage: proof(32768), Logical: 1<<35 + 16384, Leaves: 1, LastHash: 0xe03},
			},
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
		t.Fatal("ignored branch cost")
	}
	opt.Limit = 128
	cases := []func(*c.DirectoryPage, *c.DirectoryNode, *c.DirectoryNodeBranch){
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { p.Leaf.NodeBranches = 0 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { p.Leaf.NodeBranches = -1 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { p.Leaf.NodeBranches = 1024 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { x.Branches = nil },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { x.Branches = x.Branches[:1] },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { x.Branches[0].Leaves = 2 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { x.Branches[0].LastHash++ },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Leaves = -1 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Leaves = 0 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Leaves = 2 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.LastHash-- },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Logical = 1 << 35 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Logical = 1 << 36 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Logical++ },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) {
			b.Logical = x.Branches[0].Logical
		},
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) {
			b.Logical = x.Leaves[1].Logical
		},
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Offset = x.Free.Offset },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) {
			b.Offset = x.Branches[0].Offset
		},
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Offset = x.Leaves[0].Offset },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Offset = p.Leaf.Index.Offset },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Offset = p.Offset },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Offset++ },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Offset = 40960 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.Length /= 2 },
		func(p *c.DirectoryPage, x *c.DirectoryNode, b *c.DirectoryNodeBranch) { b.SHA256 = "bad" },
	}
	for i, change := range cases {
		r := sample()
		p := &r.Pages[1]
		change(p, p.Node, &p.Node.Branches[1])
		if ok(r) {
			t.Fatal("accepted", i)
		}
	}
	a := sample()
	a.Pages[2].Leaf.NodeBranches = 0
	if ok(a) {
		t.Fatal("missing branch count")
	}
	a = sample()
	a.Pages[1].Node.Leaves[1].FirstHash = 0xe01
	if !ok(a) {
		t.Fatal("legitimate equal boundary")
	}
	fmt.Println("XF07y reports", len(cases)+1, "budget", 1)
}
