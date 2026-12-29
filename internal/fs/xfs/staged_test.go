package xfs

import (
	"bytes"
	"testing"
)

// Check the conversion against an independent byte-wise oracle. Two
// otherwise identical layouts cannot establish a conversion when even
// a single extent was already written, moved, or left unwritten.
func FuzzStagedFork(f *testing.F) {
	plain := make([]byte, 32)
	be.PutUint64(plain[8:], 32<<21|8)
	be.PutUint64(plain[16:], 8<<9)
	be.PutUint64(plain[24:], 96<<21|10)
	before := bytes.Clone(plain)
	before[0], before[16] = 128, 128
	f.Add(before, plain, uint64(2), uint64(12))
	f.Add(plain, plain, uint64(2), uint64(12))
	f.Add(before, plain, uint64(2), uint64(14))
	f.Fuzz(func(t *testing.T, a, b []byte, count, seq uint64) {
		if len(a) > 4096 || len(b) > 4096 {
			return
		}
		old := inode{mode: regular, number: 193, gen: 42, birth: 87, format: extents, links: 1, size: 71047, forkBlocks: 18, releaseMapped: true, count: count, lsn: seq, body: a}
		written := old
		written.lsn, written.body = 14, b
		history := []inode{{lsn: 17}, written, old}
		row, empty, at := stagedFork(history)
		valid := len(a) == len(b) && len(a) > 0 && len(a)%16 == 0 && count == uint64(len(a)/16) && count <= 18 && seq > 0 && seq < 14
		if valid {
			for j, x := range a {
				if j%16 == 0 {
					valid = valid && x >= 128 && x-128 == b[j]
				} else {
					valid = valid && x == b[j]
				}
			}
		}
		if empty != 0 || valid != (at != 0) || valid && (at != seq || len(row) != 2) || !valid && len(row) != 3 {
			t.Fatal("invalid staged mapping")
		}
	})
}
