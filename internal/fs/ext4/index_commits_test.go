package ext4

import (
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
)

func indexSample(tail, between, before int, latest uint32) []jbd2.Transaction {
	var out []jbd2.Transaction
	for _, count := range []int{tail, between, before} {
		for i := 0; i < count; i++ {
			out = append(out, jbd2.Transaction{Sequence: latest, LogBlocks: 1, Start: 7, Commit: 7})
			latest--
		}
		out = append(out, jbd2.Transaction{Sequence: latest, Start: 8, Commit: 10, LogBlocks: 3, Blocks: []jbd2.Reference{{Target: 1, LogBlock: 9}}})
		latest--
	}
	return out
}

func TestIndexedCommitWindow(t *testing.T) {
	for i, edit := range []func(*jbd2.Transaction){
		func(x *jbd2.Transaction) { x.Start = 0 },
		func(x *jbd2.Transaction) { x.Commit++ },
		func(x *jbd2.Transaction) { x.Revoked = []uint64{1} },
		func(x *jbd2.Transaction) { x.Blocks = []jbd2.Reference{{Target: 2}} },
		func(x *jbd2.Transaction) { x.Sequence++ },
		func(x *jbd2.Transaction) { x.LogBlocks = 0 },
		func(x *jbd2.Transaction) { x.LogBlocks = 2; x.Start-- },
	} {
		for _, pos := range []int{0, 2, 4} {
			tx := indexSample(1, 1, 1, 0)
			edit(&tx[pos])
			if _, ok := indexCommits(tx); ok {
				t.Fatal(i, pos)
			}
		}
	}
	tx := indexSample(1, 1, 1, 0)
	for i := 0; i < len(tx); i++ {
		if _, ok := indexCommits(tx[:i]); ok {
			t.Fatal("missing layout", i)
		}
	}
	if slots, ok := indexCommits(tx); !ok || slots != [3]int{1, 3, 5} {
		t.Fatal(slots, ok)
	}
}

func FuzzIndexedCommitWindow(f *testing.F) {
	f.Add(uint8(0), uint8(0), uint8(0), uint32(10))
	f.Add(uint8(4), uint8(8), uint8(4), uint32(0))
	f.Add(uint8(16), uint8(0), uint8(1), uint32(2))
	f.Fuzz(func(t *testing.T, a, b, c uint8, seq uint32) {
		x, y, z := int(a%21), int(b%21), int(c%21)
		tx := indexSample(x, y, z, seq)
		ids, ok := indexCommits(tx)
		if ok != (x+y+z <= 16) || ok && ids != [3]int{x, x + y + 1, x + y + z + 2} {
			t.Fatal(ids, ok)
		}
		if !ok {
			return
		}
		// Losing any intervening record must not produce the same proof.
		if len(tx) > 3 {
			bad := append([]jbd2.Transaction(nil), tx...)
			bad[1].Sequence -= 2
			if _, ok := indexCommits(bad); ok {
				t.Fatal("nonadjacent sequences")
			}
		}
	})
}
