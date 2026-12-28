package ext4

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func FuzzOrphanTransactionGroup(z *testing.F) {
	z.Add(uint32(0), uint32(4), uint32(7), uint32(10), uint16(0), false)
	z.Add(uint32(6), uint32(4), uint32(7), uint32(10), uint16(1), false)
	z.Add(uint32(5), uint32(4), uint32(7), uint32(10), uint16(0), true)
	z.Fuzz(func(t *testing.T, seed, blk, ino, table uint32, flags uint16, bad bool) {
		g := testTableGeometry()
		g.seed = seed
		data := make([]byte, 2*g.block)
		desc := data[g.block : g.block+g.descSize]
		le.PutUint32(desc, blk)
		le.PutUint32(desc[4:], ino)
		le.PutUint32(desc[8:], table)
		le.PutUint16(desc[18:], flags)
		le.PutUint16(desc[30:], uint16(rawCRC(numbered(seed, 0), desc)))
		if bad {
			desc[30] ^= 1
		}
		view, e := f.ReaderView("journal", "version", bytes.NewReader(data), int64(len(data)), nil)
		if e != nil {
			t.Fatal(e)
		}
		h := &history{view: view, mapping: []f.Run{{Span: f.Span{Length: int64(len(data))}, State: f.Data, Physical: 4096, Member: "data"}}}
		d := &disk{geometry: g, groupsData: []group{{blockMap: 4, inodeMap: 7, table: 10}}}
		tx := orphanCheckpoint{h: h, refs: map[uint64]jbd2.Reference{2: {Target: 2, LogBlock: 1}}, checked: map[int64]bool{}}
		expected := !bad && blk == 4 && ino == 7 && table == 10 && flags&1 == 0
		for i := 0; i < 2; i++ {
			e = tx.checkGroup(t.Context(), d, 0)
			if (e == nil) != expected || tx.checked[0] != expected {
				t.Fatal(e, seed, blk, ino, table, flags, bad)
			}
		}
		if !errors.Is(tx.checkGroup(context.Background(), d, g.groups), f.ErrRange) {
			t.Fatal("bad group")
		}
		delete(tx.refs, 2)
		delete(tx.checked, 0)
		if !errors.Is(tx.checkGroup(t.Context(), d, 0), f.ErrGap) {
			t.Fatal("no same-transaction descriptor")
		}
	})
}
