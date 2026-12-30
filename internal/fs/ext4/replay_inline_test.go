package ext4

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// There are other readable bytes in the same checked log payload.
// Only the two inline value ranges belong to this object and version.
func inlineReplayFixture(t *testing.T) (*replayState, f.Object) {
	t.Helper()
	const bs = 1024
	image := make([]byte, 8*bs)
	raw := image[3*bs : 3*bs+256]
	le.PutUint16(raw, modeFile)
	le.PutUint32(raw[4:], 93)
	le.PutUint16(raw[26:], 1)
	le.PutUint32(raw[32:], inlineFlag)
	le.PutUint32(raw[100:], 20)
	le.PutUint16(raw[128:], 32)
	le.PutUint32(raw[160:], 0xea020000)
	raw[164], raw[165] = 4, 7
	le.PutUint16(raw[166:], 56)
	le.PutUint32(raw[172:], 33)
	copy(raw[180:], "data")
	copy(raw[40:100], bytes.Repeat([]byte{4}, 60))
	copy(raw[220:], bytes.Repeat([]byte{8}, 33))
	sum := rawCRC(numbered(numbered(73, 13), 20), raw)
	le.PutUint16(raw[124:], uint16(sum))
	le.PutUint16(raw[130:], uint16(sum>>16))
	v, e := f.ReaderView("journal", "v1", bytes.NewReader(image), int64(len(image)), nil)
	if e != nil {
		t.Fatal(e)
	}
	point := uint32(10)
	d := &disk{member: f.Member{ID: "data"}, geometry: geometry{id: "fs", metadata: true, inlineData: true, seed: 73, firstInode: 11, ipg: 16, inodes: 16, inodeSize: 256, block: bs, blocks: 64}, groupsData: []group{{table: 10}}}
	h := &history{view: v, external: "wal", pinned: true,
		mapping: []f.Run{{Member: "wal", State: f.Data, Span: f.Span{Length: 8 * bs}}},
		byBlock: map[uint64][]change{13: {{ref: jbd2.Reference{LogBlock: 3, Target: 13}}}},
		index:   jbd2.Index{Transactions: []jbd2.Transaction{{Sequence: 10}}}}
	r := &replayState{before: d, point: &point, h: h, journal: []f.Span{{Offset: 3 * bs, Length: bs}}}
	o := f.Object{Key: f.Key{Object: "13", Generation: "20", Volume: "fs", Snapshot: "jbd2-0000000a"}, Size: 93, Status: f.Deleted, Runs: []f.Run{
		{Span: f.Span{Length: 60}, State: f.Data, Member: "wal", Physical: 3*bs + 40, Reason: "inode inline"},
		{Span: f.Span{Offset: 60, Length: 33}, State: f.Data, Member: "wal", Physical: 3*bs + 220, Reason: "system.data"},
	}}
	return r, o
}

func TestExternalInlineProjection(t *testing.T) {
	for _, mode := range []string{"ok", "first", "next", "other-inode", "generation", "released", "mixed", "bad size", "other-volume", "changed snapshot", "revoke", "foreign target", "unlisted", "cancel"} {
		r, o := inlineReplayFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		switch mode {
		case "first":
			o.Runs[0].Physical--
		case "next":
			o.Runs[1].Physical++
		case "other-inode":
			o.Key.Object = "14"
		case "generation":
			o.Key.Generation = "21"
		case "released":
			o.Status = f.Live
		case "mixed":
			o.Runs[1].Member = "data"
		case "bad size":
			o.Size--
		case "other-volume":
			o.Key.Volume = "another"
		case "changed snapshot":
			o.Key.Snapshot = "jbd2-00000009"
		case "revoke":
			r.h.revoked = map[uint64]int{13: 0}
		case "foreign target":
			r.h.byBlock[13][0].ref.Target++
		case "unlisted":
			r.journal = nil
		case "cancel":
			cancel()
		}
		got, e := r.translate(ctx, &o)
		cancel()
		if mode == "ok" {
			if e != nil || !slices.Equal(got, o.Runs) {
				t.Fatal(e, got)
			}
		} else if e == nil || got != nil || mode == "cancel" && !errors.Is(e, context.Canceled) {
			t.Fatal(mode, e, got)
		}
	}
}

func FuzzExternalInlineProjection(fz *testing.F) {
	fz.Add(uint16(40), uint16(220), uint8(60))
	fz.Add(uint16(40), uint16(219), uint8(60))
	fz.Add(uint16(40), uint16(220), uint8(1))
	fz.Fuzz(func(t *testing.T, head, tail uint16, n uint8) {
		r, o := inlineReplayFixture(t)
		a, b, k := int64(head%1024), int64(tail%1024), int64(n%94)
		o.Runs[0].Physical = 3*1024 + a
		o.Runs[1].Physical = 3*1024 + b
		o.Runs[0].Length = k
		o.Runs[1].Offset = k
		o.Runs[1].Length = 93 - k
		got, e := r.translate(t.Context(), &o)
		if (e == nil) != (a == 40 && b == 220 && k == 60) || e != nil && got != nil {
			t.Fatal(a, b, k, got, e)
		}
	})
}
