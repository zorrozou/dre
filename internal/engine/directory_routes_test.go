package engine

import (
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Model two independent report copies, as after JSON decoding. The
// layout straddles both sides of the transaction sequence wrap.
func routeWitness() *c.DirectoryReport {
	r := indexWitness()
	for i, v := range r.Pages[5:] {
		x := v.Journal.Index
		x.Interior = &c.DirectoryIndexTree{Nodes: []c.DirectoryIndexNode{
			{Logical: 3, HomeOffset: 14 * 1024, Offset: 15 * 1024, LogBlock: 20, Sequence: ^uint32(0), Leaves: []uint32{1}},
			{Logical: 4, HomeOffset: 16 * 1024, Offset: 17 * 1024, LogBlock: 21, Sequence: 0, Leaves: []uint32{2}},
		}}
		x.LogicalNode = 3 + uint32(i)
	}
	return r
}
func routesOK(r *c.DirectoryReport) bool {
	return validDirectoryReport(r, c.Span{Length: 20 * 1024}, f.DirectoryOptions{Limit: 9}, true)
}

func TestDirectoryRoutes(t *testing.T) {
	if !routesOK(routeWitness()) {
		t.Fatal("two valid independent branches")
	}
	for i, change := range []func(*c.DirectoryIndexProof){
		func(x *c.DirectoryIndexProof) { x.Interior = nil },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes = nil },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes = x.Interior.Nodes[:1] },
		func(x *c.DirectoryIndexProof) {
			x.Interior.Nodes = make([]c.DirectoryIndexNode, c.MaxDirectoryIndexNodes+1)
		},
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Logical = 0 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Logical = 4 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Logical = 1 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Logical = 5 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Leaves = nil },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Leaves = []uint32{0} },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Leaves = []uint32{2} },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Leaves = []uint32{3} },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Leaves = []uint32{4} },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Leaves = []uint32{5} },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[0].Leaves = []uint32{1, 1} },
		func(x *c.DirectoryIndexProof) {
			x.Interior.Nodes[0].Leaves = []uint32{2}
			x.Interior.Nodes[1].Leaves = []uint32{1}
		},
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[1].Sequence = 1 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[1].Sequence = ^uint32(1) },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[1].LogBlock = 0 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[1].LogBlock = 3 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[1].LogBlock = 10 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[1].LogBlock = 11 },
		func(x *c.DirectoryIndexProof) { x.Interior.Nodes[1].LogBlock = 20 },
	} {
		r := routeWitness()
		for _, p := range r.Pages[5:] {
			change(p.Journal.Index)
		}
		if routesOK(r) {
			t.Fatal("malformed tree", i)
		}
	}
	for i, change := range []func(*c.DirectoryJournal){
		func(j *c.DirectoryJournal) { j.LogBlock = 10 },
		func(j *c.DirectoryJournal) { j.Index.LogicalNode = 0 },
		func(j *c.DirectoryJournal) { j.Index.LogicalNode = 3 },
		func(j *c.DirectoryJournal) { j.Index.LogicalNode = 5 },
		func(j *c.DirectoryJournal) { j.Index.Interior.Nodes[0].Sequence = 0 },
		func(j *c.DirectoryJournal) { j.Index.Interior.Nodes[0].Offset = 18 * 1024 },
		func(j *c.DirectoryJournal) { j.Index.Interior.Nodes[0].LogBlock = 19 },
		func(j *c.DirectoryJournal) { n := j.Index.Interior.Nodes; n[0], n[1] = n[1], n[0] },
	} {
		r := routeWitness()
		change(r.Pages[6].Journal)
		if routesOK(r) {
			t.Fatal("inconsistent route", i)
		}
	}
	// Reject overlap with a home, journal, release or metadata record.
	for at := int64(-1); at <= 20; at++ {
		for _, home := range []bool{false, true} {
			r := routeWitness()
			off := at * 1024
			if at == 18 || at == 19 {
				off++
			}
			if (home && at == 14) || (!home && at == 15) {
				continue
			}
			for _, p := range r.Pages[5:] {
				x := &p.Journal.Index.Interior.Nodes[0]
				if home {
					x.HomeOffset = off
				} else {
					x.Offset = off
				}
			}
			if routesOK(r) {
				t.Fatal("invalid address", off, home)
			}
		}
	}
}

func FuzzDirectoryRoutes(fuzz *testing.F) {
	fuzz.Add(uint32(3), uint32(1), uint32(3), uint32(20), ^uint32(0), int64(14*1024), int64(15*1024))
	fuzz.Add(uint32(4), uint32(2), uint32(3), uint32(10), uint32(0), int64(9*1024), int64(-1))
	fuzz.Fuzz(func(t *testing.T, id, leaf, match, block, seq uint32, home, copyAt int64) {
		r := routeWitness()
		for _, p := range r.Pages[5:] {
			x := &p.Journal.Index.Interior.Nodes[0]
			x.Logical, x.Leaves[0], x.LogBlock, x.Sequence, x.HomeOffset, x.Offset = id, leaf, block, seq, home, copyAt
		}
		r.Pages[5].Journal.Index.LogicalNode = match
		available := func(v int64) bool { return v%1024 == 0 && v >= 14*1024 && v < 20*1024 && v != 16*1024 && v != 17*1024 }
		want := id == 3 && leaf == 1 && match == 3 && block > 0 && block != 3 && block != 10 && block != 11 && block != 21 && (seq == 0 || seq == ^uint32(0)) && home != copyAt && available(home) && available(copyAt)
		if routesOK(r) != want {
			t.Fatal("unexpected routing decision", want)
		}
	})
}
