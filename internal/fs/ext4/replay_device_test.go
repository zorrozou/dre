package ext4

import (
	"bytes"
	"errors"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// For three changing metadata pages and a constant checked superblock,
// compare the interval sweep with every fully materialized state. One
// byte per commit: bits 0..2 select writes, bits 3..5 select values.
func FuzzExternalCheckpoint(fz *testing.F) {
	fz.Add([]byte{7, 63, 21}, byte(5))
	fz.Add([]byte{7, 9, 18, 36}, byte(2))
	fz.Add([]byte{0}, byte(0))
	fz.Fuzz(func(t *testing.T, steps []byte, target byte) {
		if len(steps) < 1 || len(steps) > 12 {
			return
		}
		const bs = 1024
		sb := make([]byte, bs)
		le.PutUint16(sb[56:], 0xef53)
		le.PutUint32(sb[100:], 0x400)
		sb[0x175] = 1
		le.PutUint32(sb[1020:], rawCRC(math.MaxUint32, sb[:1020]))
		raw := make([]byte, 8*bs)
		copy(raw[bs:], sb)
		for j := 0; j < 3; j++ {
			raw[(j+2)*bs] = (target >> j) & 1
		}
		view, e := f.ReaderView("base", "v1", bytes.NewReader(raw), int64(len(raw)), nil)
		if e != nil {
			t.Fatal(e)
		}
		d := &disk{member: f.Member{ID: "data", Size: int64(len(raw)), View: view},
			geometry: geometry{block: bs, blocks: 8, first: 1, groups: 1, bpg: 8, ipg: 8, inodeSize: 128, descSize: 64},
			tables:   []int64{4}, reservedBlocks: map[int64]bool{3: true}}
		log := jbd2.Active{Pending: len(steps)}
		log.Index.Transactions = make([]jbd2.Transaction, len(steps))
		pages := make([]byte, 3*bs)
		var values, seen byte
		want := -1
		for k, step := range steps {
			i := len(steps) - 1 - k
			tx := &log.Index.Transactions[i]
			tx.Sequence = uint32(k) - 2
			add := func(b int, p []byte) {
				tx.Blocks = append(tx.Blocks, jbd2.Reference{Target: uint64(b), LogBlock: uint32(len(pages) / bs)})
				pages = append(pages, p...)
			}
			if k == 0 {
				add(1, sb)
			}
			mask := step & 7
			values = (values &^ mask) | ((step >> 3) & mask)
			seen |= mask
			for j := 0; j < 3; j++ {
				if mask&(1<<j) == 0 {
					continue
				}
				page := make([]byte, bs)
				page[0] = (values >> j) & 1
				add(j+2, page)
			}
			if seen == 7 && values == target&7 {
				want = k
			}
		}
		v, e := f.ReaderView("journal", "v1", bytes.NewReader(pages), int64(len(pages)), nil)
		if e != nil {
			t.Fatal(e)
		}
		h := &history{view: v, mapping: []f.Run{{Member: "wal", State: f.Data, Span: f.Span{Length: int64(len(pages))}}}}
		e = d.corroborate(t.Context(), h, log)
		if (e == nil) != (want >= 0) || e != nil && !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(steps, target, want, e)
		}
	})
}
