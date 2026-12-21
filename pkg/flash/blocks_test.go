package flash_test

import (
	"bytes"
	"context"
	"math"
	"slices"
	"testing"

	m "github.com/zorrozou/dre/pkg/flash"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

func TestSparseBlocks(t *testing.T) {
	ctx := t.Context()
	v := reader(t, "raw", []byte("AAABBBCCCDEE"))
	cfg := m.BlockLayout{Image: "i", Volume: "v", Kind: "image", Unit: 3, Length: math.MaxInt64}
	ref := func(at int64, logical uint64, state m.State) m.BlockRef {
		return m.BlockRef{Candidate: m.Candidate{Key: m.Key{Image: "i", Volume: "v", Logical: logical}, State: state, Physical: at / 3, Source: "header"}, Record: at, Address: at}
	}
	last := uint64((cfg.Length - 1) / cfg.Unit)
	a := ref(0, 0, m.Present)
	for _, bad := range [][]m.BlockRef{{a, a}, {a, ref(0, 1, m.Present)}, {ref(1, last+1, m.Present)}, {ref(10, 0, m.Present)}, {ref(-1, 1, m.Unavailable)}, {ref(math.MaxInt64, 1, m.Conflict)}} {
		if _, e := m.NewBlocks(ctx, "s", v, cfg, bad); e == nil {
			t.Fatal(bad)
		}
	}
	b, e := m.NewBlocks(ctx, "s", v, cfg, []m.BlockRef{a, ref(3, 0, m.Present), ref(6, 1, m.Revoked), ref(9, last, m.Present)})
	if e != nil {
		t.Fatal(e)
	}
	for k, state := range []m.State{m.Conflict, m.Revoked, m.Absent} {
		pick, e := b.Decision(uint64(k))
		if e != nil || pick.State != state {
			t.Fatal(k, pick, e)
		}
	}
	got, e := layout.Trace(ctx, b, f.Span{Length: 12})
	if e != nil || got.Missing != 12 {
		t.Fatal(e, got)
	}
	d, ok, e := f.Exact(ctx, b, math.MaxInt64-1, 1)
	if e != nil || !ok || string(d) != "D" {
		t.Fatal(d, ok, e)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = m.NewBlocks(stopped, "v", v, cfg, nil); e != context.Canceled {
		t.Fatal(e)
	}
	if e = b.Read(stopped, f.Span{Length: 1}, func(f.Piece) error { return nil }); e != context.Canceled {
		t.Fatal(e)
	}
}
func FuzzBlocks(fz *testing.F) {
	fz.Add([]byte{0, 12, 18, 3, 7, 25, 34, 80}, uint8(9), uint8(7))
	fz.Fuzz(func(t *testing.T, codes []byte, unit, tail uint8) {
		if len(codes) == 0 || len(codes) > 32 {
			return
		}
		w := int64(unit%16) + 1
		length := w*7 + 1 + int64(tail)%w
		raw := make([]byte, w*int64(len(codes)))
		cfg := m.BlockLayout{Image: "i", Volume: "v", Kind: "test", Length: length, Unit: w}
		var refs []m.BlockRef
		var winners [8]int
		for i, x := range codes {
			at := int64(i) * w
			for j := int64(0); j < w; j++ {
				raw[at+j] = byte(i + 1)
			}
			st := [4]m.State{m.Present, m.Revoked, m.Unavailable, m.FailedMove}[(x>>3)&3]
			key := x % 8
			if st != m.FailedMove {
				winners[key] = 0
				if st == m.Present {
					winners[key] = i + 1
				}
			}
			refs = append(refs, m.BlockRef{Candidate: m.Candidate{Key: m.Key{Image: "i", Volume: "v", Logical: uint64(key)}, Physical: int64(i), Order: uint64(i), State: st, Source: "s"}, Address: at})
		}
		slices.Reverse(refs)
		b, e := m.NewBlocks(t.Context(), "mapped", reader(t, "capture", raw), cfg, refs)
		if e != nil {
			t.Fatal(e)
		}
		var used int64
		e = b.Read(t.Context(), f.Span{Length: length}, func(p f.Piece) error {
			if p.Offset != used || p.Length != min(w, length-used) {
				t.Fatal(p, used)
			}
			winner := winners[used/w]
			if winner == 0 {
				if p.State != f.Missing || len(p.Bytes) != 0 {
					t.Fatal(p)
				}
			} else if p.State != f.Data || !bytes.Equal(p.Bytes, bytes.Repeat([]byte{byte(winner)}, int(p.Length))) || p.Mapping.Address != int64(winner-1)*w {
				t.Fatal(p, winner)
			}
			used += p.Length
			return nil
		})
		if e != nil || used != length {
			t.Fatal(e, used)
		}
	})
}
