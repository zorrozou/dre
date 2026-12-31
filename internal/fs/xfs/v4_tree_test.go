package xfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Assemble two independent three-level trees at 1 KiB per page. Only
// the metadata is backed by the test reader. All block numbers in the
// free records are outside its backing buffer.
func threeV4Indexes(t *testing.T) ([]byte, []region) {
	t.Helper()
	const size, branches, leaves, per = 1024, 2, 84, 63
	raw := make([]byte, 200*size)
	h := raw[512:1024]
	copy(h, "XAGF")
	put := be.PutUint32
	put(h[4:], 1)
	put(h[12:], 32768)
	var rows []region
	var total uint32
	for i := range leaves * per {
		start := int64(500 + 4*i)
		length := int64(i%3 + 1)
		total += uint32(length)
		rows = append(rows, region{start, start + length})
	}
	put(h[16:], 2)
	put(h[20:], 100)
	put(h[28:], 3)
	put(h[32:], 3)
	put(h[52:], total)
	put(h[56:], 3)
	put(h[60:], 2*(leaves+branches))
	for kind, root := range []int{2, 100} {
		order := rows
		if kind != 0 {
			order = nil
			for n := int64(1); n <= 3; n++ {
				for _, r := range rows {
					if r.end-r.first == n {
						order = append(order, r)
					}
				}
			}
		}
		page := func(no, level, count, idx, n int) []byte {
			b := raw[no*size : (no+1)*size]
			if kind == 0 {
				copy(b, "ABTB")
			} else {
				copy(b, "ABTC")
			}
			be.PutUint16(b[4:], uint16(level))
			be.PutUint16(b[6:], uint16(count))
			be.PutUint64(b[8:], ^uint64(0))
			if idx != 0 {
				put(b[8:], uint32(no-1))
			}
			if idx+1 < n {
				put(b[12:], uint32(no+1))
			}
			return b
		}
		point := func(parent []byte, i, no int, child []byte) {
			copy(parent[16+8*i:], child[16:24])
			put(parent[16+84*8+i*4:], uint32(no))
		}
		top := page(root, 2, 2, 0, 1)
		for p := range branches {
			middle := page(root+1+p, 1, 42, p, branches)
			for j := range 42 {
				k := 42*p + j
				no := root + 3 + k
				leaf := page(no, 0, per, k, leaves)
				for i, r := range order[k*per : (k+1)*per] {
					put(leaf[16+i*8:], uint32(r.first))
					put(leaf[20+i*8:], uint32(r.end-r.first))
				}
				point(middle, j, no, leaf)
			}
			point(top, p, root+1+p, middle)
		}
	}
	return raw, rows
}

func TestV4TreesThreeLevels(t *testing.T) {
	raw, rows := threeV4Indexes(t)
	check := func(ctx context.Context, lazy bool, gaps ...f.Span) (ag, error) {
		t.Helper()
		d := &disk{geometry: geometry{v4: true, v4Lazy: lazy, block: 1024, sector: 512, agblocks: 32768, blocks: 98304, ags: 3, logstart: 40000, logblocks: 512}, groups: make([]ag, 3)}
		v, e := f.ReaderView("input", "trees", bytes.NewReader(raw), d.block*d.blocks, gaps)
		if e != nil {
			t.Fatal(e)
		}
		d.m.View = v
		e = d.tree(ctx, 0, true)
		return d.groups[0], e
	}
	ctx := t.Context()
	got, e := check(ctx, true)
	if e != nil || !got.spaceOK || !slices.Equal(got.extents, rows) || len(got.system) != 174 {
		t.Fatal(len(got.extents), len(got.system), e)
	}
	if a, e := check(ctx, false); e == nil || a.spaceOK {
		t.Fatal("counter on a layout without lazy accounting")
	}
	be.PutUint32(raw[512+60:], 0)
	if a, e := check(ctx, false); e != nil || !slices.Equal(a.extents, rows) {
		t.Fatal(e)
	}
	be.PutUint32(raw[512+60:], 172)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := check(canceled, true); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	cases := 0
	for _, n := range []int{2, 3, 4, 5, 46, 47, 88, 100, 101, 102, 103, 144, 145, 186} {
		for _, at := range []int{0, 4, 6, 8, 12, 19, 23} {
			i := n*1024 + at
			raw[i] ^= 1
			a, e := check(ctx, true)
			if e == nil || a.spaceOK || len(a.extents) > 0 {
				t.Fatal(n, at, e)
			}
			raw[i] ^= 1
			cases++
		}
		a, e := check(ctx, true, f.Span{Offset: int64(n)*1024 + 19, Length: 1})
		if !errors.Is(e, f.ErrGap) || a.spaceOK {
			t.Fatal(n, e)
		}
		cases++
	}
	// Change two interior length keys in the address-sorted tree,
	// leaving addresses, the sum of free blocks and longest run intact.
	raw[5*1024+31], raw[5*1024+39] = 3, 2
	if a, e := check(ctx, true); e == nil || a.spaceOK {
		t.Fatal("conflicting count tree accepted")
	}
	fmt.Println("XF06c.2f synthetic", len(rows), len(got.system), cases+1)
}

func TestV4TreesTransactions(t *testing.T) {
	initialized := func() *disk {
		d := &disk{geometry: geometry{v4: true, block: 4096, ags: 3, blocks: 6144, agblocks: 2048, logstart: 2148, logblocks: 128, remaining: []bool{true, true, true}}, groups: make([]ag, 3), secondary: true}
		d.groups[1] = ag{filesOK: true, spaceOK: true}
		return d
	}
	frames := exampleSpan()
	r, e := feedLogFrames(t.Context(), initialized(), frames)
	if e != nil || len(r.buffers) != 1 || string(r.buffers[0][1]) != "firstlast" {
		t.Fatal(e, r)
	}
	for i, change := range []func(*disk){
		func(d *disk) { d.external = true },
		func(d *disk) { d.secondary = false; d.external = true },
		func(d *disk) { d.secondary = false },
		func(d *disk) { d.remaining = nil },
		func(d *disk) { d.remaining[1] = false },
		func(d *disk) { d.groups[1].filesOK = false },
		func(d *disk) { d.groups[1].spaceOK = false },
		func(d *disk) { d.logstart = 6144 },
		func(d *disk) { d.logblocks = 2048 },
		func(d *disk) { d.agblocks = 0 },
	} {
		d := initialized()
		change(d)
		out, e := feedLogFrames(t.Context(), d, frames)
		if e == nil || out.lsn != 0 {
			t.Fatal(i, e, out.lsn)
		}
	}
	for j := range frames {
		frames[j].lsn += 1 << 32
	}
	if out, e := feedLogFrames(t.Context(), initialized(), frames); e == nil || out.lsn != 0 {
		t.Fatal("unverified later cycle")
	}
}
