package xfs

import (
	"bytes"
	"testing"
)

// Compare the parser with two fixed FIEMAP-like runs. An earlier image
// can repeat the complete reservation, or end exactly at the first run.
// A record carrying an arbitrary, shorter logical length is not a prefix.
func FuzzReservationHistory(f *testing.F) {
	const block = 4096
	written := make([]byte, 32)
	be.PutUint64(written[8:], 32<<21|8)
	be.PutUint64(written[16:], 8<<9)
	be.PutUint64(written[24:], 96<<21|10)
	full := bytes.Clone(written)
	full[0], full[16] = 128, 128
	f.Add(full[:16], uint64(1), uint64(8), int64(8*block), uint64(12))
	f.Add(full, uint64(2), uint64(18), int64(71047), uint64(12))
	f.Add(written[:16], uint64(1), uint64(8), int64(8*block), uint64(12))
	f.Add(full[:16], uint64(1), uint64(8), int64(8*block-1), uint64(12))
	f.Add(full[:16], ^uint64(0), uint64(8), int64(8*block), uint64(12))
	f.Fuzz(func(t *testing.T, b []byte, count, blocks uint64, size int64, at uint64) {
		if len(b) > 4096 {
			return
		}
		in := inode{number: 193, gen: 7, birth: 27, mode: regular, format: extents, releaseMapped: true, links: 1, lsn: 16, count: 2, size: 71047, forkBlocks: 18, body: written}
		all := in
		all.lsn, all.body = 14, full
		early := all
		early.lsn, early.size, early.count, early.forkBlocks, early.body = at, size, count, blocks, b
		core, empty, chain := releaseFork([]inode{{lsn: 20}, in, all, early}, block)
		valid := at > 0 && at < 14 && ((size == 8*block && count == 1 && blocks == 8 && bytes.Equal(b, full[:16])) || (size == 71047 && count == 2 && blocks == 18 && bytes.Equal(b, full)))
		if empty != 0 || valid != (len(chain) == 2) || valid && (len(core) != 2 || chain.first() != at) || !valid && len(chain) != 0 {
			t.Fatalf("prefix %d at %d, valid %v, chain %d", count, at, valid, len(chain))
		}
	})
}
