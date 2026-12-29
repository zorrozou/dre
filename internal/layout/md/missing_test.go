package md

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"math/bits"
	"testing"
)

func TestProposalMissing(t *testing.T) {
	for loss := range 2 {
		original, in := inspectedPair()
		inv := c.MDInventory{Inputs: in[1-loss : 2-loss]}
		group(&inv)
		a := inv.Arrays[0]
		if a.Status != "degraded" || !a.Clean || a.Members[loss] != "" {
			t.Fatal(a)
		}
		opt, n, e := Proposal(a, inv.Inputs, loss)
		if e != nil || n != 65536 || opt.Array != a.Array || opt.Events != 37 || len(opt.InputsSHA256) != 64 {
			t.Fatal(opt, n, e)
		}
		fail := func(set c.MDArray, x []c.MDInput, slots ...int) {
			t.Helper()
			if v, b, err := Proposal(set, x, slots...); err == nil || v.Array != "" || v.InputsSHA256 != "" || b != 0 {
				t.Fatalf("unexpected proposal for %v %v %d", slots, v, b)
			}
		}
		fail(original, in, loss)
		for _, slots := range [][]int{nil, {-1}, {2}, {1 - loss}, {loss, loss}, {1, 0}, {0, 1}} {
			fail(a, inv.Inputs, slots...)
		}
		for i := range 6 {
			bad := a
			switch i {
			case 0:
				bad.Clean = false
			case 1:
				bad.Status = "consistent"
			case 2:
				bad.Status = "ambiguous"
			case 3:
				bad.Issues = []string{"stale"}
			case 4:
				bad.Excluded = []string{"another"}
			case 5:
				bad.Members = make([]string, maxSlots+1)
			}
			fail(bad, inv.Inputs, loss)
		}
		fail(a, in[loss:loss+1], loss)
	}
}

// Compare the bounded period check with a walk over every logical chunk.
// The independent media producer in test/compose_missing.py also checks
// the resulting decision against a separately constructed ownership map.
func TestTenMissingCoverage(t *testing.T) {
	count := 0
	for _, r := range [][5]int{{3, 2, 1, 0, 0}, {4, 2, 1, 0, 0}, {5, 3, 1, 0, 0}, {5, 1, 2, 0, 0}, {4, 1, 2, 1, 0}, {6, 1, 2, 1, 2}, {6, 2, 2, 0, 0}, {7, 1, 3, 1, 2}, {8, 2, 2, 1, 2}} {
		n := r[0]
		for _, rows := range []int64{3, 9, 17} {
			set := c.MDArray{Level: 10, Layout: uint32(r[1] | r[2]<<8 | r[3]<<16 | r[4]<<17), Chunk: 4096, Component: rows * 4096, Members: make([]string, n)}
			g, _, err := newTen(set)
			if err != nil {
				t.Fatal(set, err)
			}
			for mask := 1; mask < (1<<n)-1; mask++ {
				a := array{layout: set, ten: g, slots: make([]slot, n)}
				for i := range n {
					if mask&(1<<i) == 0 {
						a.slots[i].disk = &c.MDRecord{}
					}
				}
				want := true
				for x := int64(0); x < g.usable; x++ {
					locations, e := g.locations(x)
					found := false
					for _, p := range locations {
						if mask&(1<<p.slot) == 0 {
							found = true
						}
					}
					if e != nil || !found {
						want = false
						break
					}
				}
				if a.toleratesMissing(bits.OnesCount(uint(mask))) != want {
					t.Fatalf("shape %v rows %d mask %d want %v", r, rows, mask, want)
				}
				count++
			}
		}
	}
	t.Logf("checked %d RAID10 masks", count)
}

func FuzzMDMissingSlots(f *testing.F) {
	f.Add(0, 1, 1, true)
	f.Add(1, 0, -1, false)
	f.Add(1, 1, 0, true)
	f.Fuzz(func(t *testing.T, loss, claimed, extra int, clean bool) {
		loss &= 1
		_, in := inspectedPair()
		inv := c.MDInventory{Inputs: in[1-loss : 2-loss]}
		group(&inv)
		a := inv.Arrays[0]
		a.Clean = clean
		slots := []int{claimed}
		if extra >= 0 {
			slots = append(slots, extra)
		}
		_, n, e := Proposal(a, inv.Inputs, slots...)
		if (e == nil) != (clean && loss == claimed && extra < 0) || e == nil && n != 65536 || e != nil && n != 0 {
			t.Fatalf("loss %d %v %v %d %v", loss, slots, clean, n, e)
		}
	})
}
