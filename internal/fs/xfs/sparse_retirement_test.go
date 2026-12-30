package xfs

import (
	"bytes"
	"slices"
	"testing"

	u "github.com/zorrozou/dre/pkg/usage"
)

func sparseExample(data bool) (inode, []inode) {
	now, h := sharedRetirementExample()
	clear := h[1]
	file := h[4]
	file.size = 12837
	if data {
		file.count = 1
		file.forkBlocks = 1
		be.PutUint64(file.body, 2<<9)
		be.PutUint64(file.body[8:], 14<<21|1)
	} else {
		file.body = nil
		file.count = 0
		file.forkBlocks = 0
	}
	now.body = make([]byte, 336)
	unlink := file
	unlink.lsn, unlink.links, unlink.body = 30, 0, bytes.Clone(file.body)
	return now, []inode{h[0], clear, unlink, file}
}

func TestSparseSequence(t *testing.T) {
	for _, data := range []bool{false, true} {
		slot, h := sparseExample(data)
		original := slices.Clone(h)
		for count := 1; count <= 4; count++ {
			v, ok := sparseSequence(slot, clearedHistory(h, count), 60)
			if !ok || !v.paired || v.unlink != 30 || v.clear != 40 || v.linked.size != 12837 || v.linked.lsn != 10 {
				t.Fatal(data, count)
			}
		}
		if _, ok := sparseSequence(slot, clearedHistory(h, 5), 60); ok {
			t.Fatal("too many checkpoints")
		}
		for _, change := range []func(*inode){
			func(v *inode) { v.size++ }, func(v *inode) { v.gen++ }, func(v *inode) { v.birth++ },
			func(v *inode) { v.number++ }, func(v *inode) { v.forkBlocks++ }, func(v *inode) { v.count++ },
			func(v *inode) { v.format = btree }, func(v *inode) { v.mode = directory }, func(v *inode) { v.lsn = 0 },
			func(v *inode) { v.attributeCount++ }, func(v *inode) { v.realtime = true },
			func(v *inode) { v.releaseMapped = false }, func(v *inode) { v.coreOnly = true },
			func(v *inode) { v.linkedCore = true }, func(v *inode) { v.body = append(bytes.Clone(v.body), 0) },
		} {
			for i := range h {
				broken := slices.Clone(h)
				change(&broken[i])
				if _, ok := sparseSequence(slot, broken, 60); ok {
					t.Fatalf("record %d %+v", i, broken[i])
				}
			}
		}
		if _, ok := sparseSequence(slot, []inode{h[0], h[1], h[3]}, 60); ok == data {
			t.Fatal("unlink and clear together")
		}
		if _, ok := sparseSequence(slot, h, 50); ok {
			t.Fatal("endpoint")
		}
		if data {
			copy(slot.body, h[3].body)
			if _, ok := sparseSequence(slot, h, 60); !ok {
				t.Fatal("identical remainder")
			}
			slot.body[12] ^= 1
			if _, ok := sparseSequence(slot, h, 60); ok {
				t.Fatal("changed remainder")
			}
		} else {
			slot.body[335] = 1
			if _, ok := sparseSequence(slot, h, 60); ok {
				t.Fatal("unexplained mapping")
			}
		}
		for i := range original {
			if h[i].lsn != original[i].lsn || !bytes.Equal(h[i].body, original[i].body) {
				t.Fatal("mutation")
			}
		}
	}
}

func TestSparseEarlierOwner(t *testing.T) {
	_, h := sparseExample(true)
	old := h[3]
	reset := h[1]
	reset.links = 1
	claim := u.Observation{Owner: owner(old), At: logged(old), Kind: u.Claimed, Confirmed: true}
	if !earlierSparseRelease([]inode{reset, old}, claim, 50) {
		t.Fatal("released")
	}
	for j, change := range []func(*inode){
		func(v *inode) { v.lsn = 50 }, func(v *inode) { v.lsn = 10 }, func(v *inode) { v.gen++ },
		func(v *inode) { v.birth++ }, func(v *inode) { v.number++ }, func(v *inode) { v.mode = directory },
		func(v *inode) { v.coreOnly = true }, func(v *inode) { v.releaseMapped = false },
		func(v *inode) { v.size = 1 }, func(v *inode) { v.count = 1 }, func(v *inode) { v.body = []byte{0} },
		func(v *inode) { v.forkBlocks++ }, func(v *inode) { v.links = 0 },
	} {
		test := reset
		change(&test)
		if earlierSparseRelease([]inode{test, old}, claim, 50) {
			t.Fatal(j)
		}
	}
	for _, seq := range [][]inode{{old}, {reset, old, old}, {reset, reset, old}, {old, reset}} {
		if earlierSparseRelease(seq, claim, 50) {
			t.Fatal("insufficient sequence")
		}
	}
	for _, change := range []func(*u.Observation){
		func(c *u.Observation) { c.At.Timeline = "other" }, func(c *u.Observation) { c.Owner = "other" },
		func(c *u.Observation) { c.Confirmed = false }, func(c *u.Observation) { c.At.Order = 0 },
	} {
		test := claim
		change(&test)
		if earlierSparseRelease([]inode{reset, old}, test, 50) {
			t.Fatal("wrong observer")
		}
	}
}

func FuzzSparseSequence(f *testing.F) {
	for _, n := range []uint8{0, 1, 2, 3, 4, 5, 6} {
		f.Add(n, true, uint64(0), uint64(0), uint32(0), uint64(0))
		f.Add(n, false, uint64(0), uint64(0), uint32(0), uint64(0))
	}
	f.Fuzz(func(t *testing.T, n uint8, hasData bool, size, stamp uint64, gen uint32, count uint64) {
		slot, h := sparseExample(hasData)
		h[2].size ^= int64(size)
		h[2].lsn ^= stamp
		h[2].gen ^= gen
		h[2].count ^= count
		times := int(n % 8)
		_, ok := sparseSequence(slot, clearedHistory(h, times), 60)
		want := times >= 1 && times <= 4 && gen == 0 && size == 0 && count == 0 && h[2].lsn > h[3].lsn && h[2].lsn < h[1].lsn
		if want && !ok {
			t.Fatal("valid pair rejected")
		}
		if ok && !want {
			// A second clear is not contradictory if it is byte-for-byte
			// identical to an empty core with no remaining allocation.
			if hasData || h[2].size != 0 || h[2].count != 0 || gen != 0 || times > 3 || h[2].lsn >= h[1].lsn || h[2].lsn <= h[3].lsn {
				t.Fatal("invalid pair accepted")
			}
		}
	})
}
