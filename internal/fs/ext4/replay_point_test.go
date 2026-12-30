package ext4

import (
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestReplayPointSources(t *testing.T) {
	const bs = 4096
	point := uint32(0)
	fixture := func() *replayState {
		d := &disk{member: f.Member{ID: "data"}}
		d.block = bs
		return &replayState{before: d, point: &point,
			h: &history{mapping: []f.Run{
				{Span: f.Span{Length: 3 * bs}, Physical: 20 * bs, Member: "data", State: f.Data},
				{Span: f.Span{Offset: 3 * bs, Length: 8 * bs}, Physical: 8 * bs, Member: "data", State: f.Data},
			}},
			log: jbd2.Active{Index: jbd2.Index{Transactions: []jbd2.Transaction{
				{Sequence: 0, Start: 1, Blocks: []jbd2.Reference{{LogBlock: 2}, {LogBlock: 3, Escaped: true}, {LogBlock: 4, Escaped: true}}},
			}}},
		}
	}
	r := fixture()
	if e := r.indexPayloads(t.Context()); e != nil {
		t.Fatal(e)
	}
	for _, row := range []struct {
		off, n int64
		allow  bool
	}{
		{20 * bs, 8, false}, // superblock
		{21 * bs, 4, true}, {21*bs + 1, 4, false}, {21*bs + 4, 3, false},
		{22 * bs, bs, true}, {22*bs + bs - 1, 2, false},
		{8 * bs, 4, false}, {8*bs + 4, bs - 4, true}, {9*bs + 6, 19, true},
		{10 * bs, 99, false}, // commit
		{11 * bs, 9, false},  // possible later write
		{100 * bs, 8, false}, // home
	} {
		obj := f.Object{Key: f.Key{Snapshot: "old"}, Runs: []f.Run{{Span: f.Span{Length: row.n}, Physical: row.off, Member: "data", State: f.Data}}}
		r.pinObject(&obj)
		x := obj.Runs[0]
		if (x.State == f.Data) != row.allow || !row.allow && (x.State != f.Missing || x.Physical != 0 || x.Member != "" || len(obj.Evidence) != 1) || obj.Key.Snapshot != "replay-at-00000000-old" {
			t.Fatal(row, x)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if e := fixture().indexPayloads(cancelled); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	bad := fixture()
	bad.log.Index.Transactions[0].Blocks[0].LogBlock = 11
	if e := bad.indexPayloads(t.Context()); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("outside log", e)
	}
	bad = fixture()
	bad.log.Index.Transactions[0].Blocks[0].LogBlock = 3
	if e := bad.indexPayloads(t.Context()); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("duplicate", e)
	}
}
