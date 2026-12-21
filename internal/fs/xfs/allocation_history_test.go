package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func allocationGroup() *disk {
	return &disk{geometry: geometry{agblocks: 256, ags: 1, blocks: 256, logstart: 100, logblocks: 4, block: 4096, sector: 512, meta: bytes.Repeat([]byte{13}, 16), id: "v"}}
}
func logBuffer(kind uint16, sector uint64, blocks uint16, b []byte) [][]byte {
	h := make([]byte, 24)
	le.PutUint16(h, 0x123c)
	le.PutUint16(h[2:], 2)
	le.PutUint16(h[4:], kind<<11)
	le.PutUint16(h[6:], blocks)
	le.PutUint64(h[8:], sector)
	le.PutUint32(h[16:], 1)
	le.PutUint32(h[20:], 1)
	return [][]byte{h, b}
}
func picture(d *disk, lsn uint64, n uint32) logRecord {
	h, b := make([]byte, 128), make([]byte, 128)
	copy(h, "XAGF")
	be.PutUint32(h[4:], 1)
	be.PutUint32(h[12:], 256)
	be.PutUint32(h[16:], 1)
	be.PutUint32(h[28:], 1)
	be.PutUint32(h[52:], n)
	be.PutUint32(h[56:], n)
	copy(h[64:], d.meta)
	copy(b, "AB3B")
	be.PutUint16(b[6:], 1)
	be.PutUint64(b[8:], ^uint64(0))
	be.PutUint64(b[16:], 8)
	copy(b[32:], d.meta)
	be.PutUint32(b[56:], 16)
	be.PutUint32(b[60:], n)
	return logRecord{lsn: lsn, buffers: [][][]byte{logBuffer(5, 1, 1, h), logBuffer(4, 8, 8, b)}}
}
func TestLoggedSpaceTransitions(t *testing.T) {
	d := allocationGroup()
	q := u.Query{Member: "data", Span: f.Span{Offset: 40*4096 + 17, Length: 73}}
	state := logSpace{d: d, q: q, later: map[int64]freeImage{}}
	var obs []u.Observation
	emit := func(r u.Observation) error { obs = append(obs, r); return nil }
	for _, r := range []logRecord{picture(d, 30, 48), picture(d, 29, 3), picture(d, 21, 48)} {
		if err := state.observe(context.Background(), r, emit); err != nil {
			t.Fatal(err)
		}
	}
	if state.incomplete || len(obs) != 2 || obs[0].Kind != u.Released || obs[0].At.Order != 30 || obs[1].Kind != u.Claimed || obs[1].At.Order != 29 || obs[0].Span != q.Span || !obs[0].Confirmed {
		t.Fatal(state, obs)
	}
	if e := state.observe(context.Background(), picture(d, 10, 8), func(u.Observation) error { return f.ErrBudget }); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}
func TestLoggedSpaceBreaks(t *testing.T) {
	d := allocationGroup()
	for i, damage := range []func(*logRecord){
		func(r *logRecord) { r.buffers = r.buffers[1:] },
		func(r *logRecord) { r.buffers = r.buffers[:1] },
		func(r *logRecord) { r.buffers = append(r.buffers, r.buffers[0]) },
		func(r *logRecord) { r.buffers[1][0][4] |= 2 },
		func(r *logRecord) { r.buffers[1][0][8] = 16 },
		func(r *logRecord) { r.buffers[1][0][20] = 5 },
		func(r *logRecord) { r.buffers[0][0][16] = 0xff },
		func(r *logRecord) { r.buffers[1][1] = r.buffers[1][1][:60] },
		func(r *logRecord) { r.buffers[0][1][16] ^= 1 },
		func(r *logRecord) { r.buffers[0][1][31] = 2 },
		func(r *logRecord) { r.buffers[0][1][55] ^= 1 },
		func(r *logRecord) { r.buffers[0][1][59] ^= 1 },
		func(r *logRecord) { r.buffers[0][1][64] ^= 1 },
		func(r *logRecord) { r.buffers[1][1][7] = 10 },
		func(r *logRecord) { r.buffers[1][1][8] = 0 },
		func(r *logRecord) { r.buffers[1][1][23] = 7 },
		func(r *logRecord) { r.buffers[1][1][32] ^= 1 },
		func(r *logRecord) { r.buffers[1][1][48] ^= 1 },
		func(r *logRecord) { r.buffers[1][1][59] = 1 },
		func(r *logRecord) { r.buffers[1][1][59] = 99 },
		func(r *logRecord) { r.buffers[1][1][59] = 254 },
		func(r *logRecord) { r.buffers[1][1][63] = 0 },
	} {
		q := u.Query{Member: "data", Span: f.Span{Length: 256 * 4096}}
		state := logSpace{d: d, q: q, later: map[int64]freeImage{}}
		r := picture(d, 25, 22)
		damage(&r)
		for _, record := range []logRecord{picture(d, 33, 48), r, picture(d, 18, 3)} {
			if e := state.observe(context.Background(), record, func(u.Observation) error { t.Fatal("crossed damaged record", i); return nil }); e != nil {
				t.Fatal(e)
			}
		}
		if !state.incomplete {
			t.Fatal("gap not marked", i)
		}
	}
}
func FuzzSpaceLog(t *testing.F) {
	d := allocationGroup()
	r := picture(d, 15, 8)
	t.Add(r.buffers[0][0], r.buffers[0][1], r.buffers[1][0], r.buffers[1][1])
	t.Fuzz(func(t *testing.T, a, b, c, e []byte) {
		q := u.Query{Member: "data", Span: f.Span{Length: 256 * 4096}}
		state := logSpace{d: d, q: q, later: map[int64]freeImage{}}
		visit := func(r u.Observation) error {
			if !q.Contains(r.Span) || r.Kind != u.Claimed && r.Kind != u.Released || r.At.Order != 40 {
				t.Fatal(r)
			}
			return nil
		}
		if e := state.observe(context.Background(), picture(d, 40, 48), visit); e != nil {
			t.Fatal(e)
		}
		_ = state.observe(context.Background(), logRecord{lsn: 30, buffers: [][][]byte{{a, b}, {c, e}}}, visit)
	})
}
