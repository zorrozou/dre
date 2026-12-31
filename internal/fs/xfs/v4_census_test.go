package xfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Three AGs with gaps in the encoded address space. The inode's
// in-fork root points into group zero. Two leaves in group one describe
// data in groups zero and two. No file data is read by the census.
func TestV4OwnerBmap(t *testing.T) {
	const size = 1024
	const cap = (size - 24) / 16
	const branch = 20
	const left = 300 + 17
	const right = 300 + 18
	const first = 512 + 17
	const second = 512 + 18
	const count = 31
	const end = math.MaxUint64
	raw := make([]byte, (right+1)*size)
	root := make([]byte, 68)
	put := be.PutUint64
	node := func(k int, level, n uint16, l, r uint64) []byte {
		page := raw[k*size : (k+1)*size]
		copy(page, "BMAP")
		be.PutUint16(page[4:], level)
		be.PutUint16(page[6:], n)
		put(page[8:], l)
		put(page[16:], r)
		return page[24:]
	}
	be.PutUint16(root, 2)
	be.PutUint16(root[2:], 1)
	put(root[4:], 5)
	put(root[4+4*8:], branch)
	top := node(branch, 1, 2, end, end)
	put(top, 5)
	put(top[8:], 5+2*count)
	put(top[8*cap:], first)
	put(top[8*(cap+1):], second)
	for k, b := range [][]byte{node(left, 0, count, end, second), node(right, 0, count, first, end)} {
		for i := 0; i < count; i++ {
			logical := uint64(5 + 2*(k*count+i))
			physical := uint64(120 + i + k*1024)
			put(b[16*i:], logical<<9)
			put(b[16*i+8:], physical<<21|1)
		}
	}
	attempt := func(ctx context.Context, change func(*v4Census), gaps ...f.Span) (*v4Census, int64, error) {
		t.Helper()
		d := &disk{geometry: geometry{v4: true, block: size, agblocks: 300, ags: 3, blocks: 900, agbits: 9, logstart: 710, logblocks: 4}, groups: make([]ag, 3)}
		v, e := f.ReaderView("data", "1", bytes.NewReader(raw), d.block*d.blocks, gaps)
		if e != nil {
			t.Fatal(e)
		}
		d.m.View = v
		for i := range d.groups {
			d.groups[i] = ag{spaceOK: true, filesOK: true, system: []region{{0, 2}}}
		}
		a := &v4Census{d: d, claims: make([][]v4OwnerRun, 3)}
		if change != nil {
			change(a)
		}
		n, e := a.tree(ctx, root, 2*count, a.mapping != nil)
		return a, n, e
	}
	ctx := t.Context()
	a, n, e := attempt(ctx, nil)
	if e != nil || n != 2*count+3 || a.blocks != n || a.pages != 3 || len(a.claims[0]) != count+1 || len(a.claims[1]) != 2 || len(a.claims[2]) != count {
		t.Fatal(n, e, a)
	}
	{
		capture := func(c *v4Census) { c.mapping = &v4DirMap{} }
		c, used, err := attempt(ctx, capture)
		if err != nil || used != n || c.pages != 3 {
			t.Fatal(used, err)
		}
		m := c.mapping
		if len(m.pages) != 3 || len(m.records) != 2*count*16 {
			t.Fatal(m)
		}
		expected := make([]byte, 0, len(m.records))
		for i, block := range []int{branch, left, right} {
			if m.pages[i].Offset != int64(block*size) || m.pages[i].Length != size {
				t.Fatal(i, m.pages)
			}
			if i > 0 {
				at := block*size + 24
				expected = append(expected, raw[at:at+count*16]...)
			}
		}
		if !bytes.Equal(m.records, expected) {
			t.Fatal("record order")
		}
		if err := m.recheck(ctx, c.d, 2*count); err != nil {
			t.Fatal(err)
		}
		changes := 0
		for _, block := range []int{branch, left, right} {
			for _, off := range []int{0, 17, 31, 24 + 8*cap + 7, size - 1} {
				raw[block*size+off] ^= 1
				err := m.recheck(ctx, c.d, 2*count)
				if !errors.Is(err, f.ErrCorrupt) || !bytes.Equal(m.records, expected) {
					t.Fatal(block, off, err)
				}
				raw[block*size+off] ^= 1
				changes++
			}
			other, _, err := attempt(ctx, nil, f.Span{Offset: int64(block*size + 6), Length: 1})
			if !errors.Is(err, f.ErrGap) || !errors.Is(m.recheck(ctx, other.d, 2*count), f.ErrGap) {
				t.Fatal(block, err)
			}
		}
		if err := m.recheck(ctx, c.d, 2*count); err != nil {
			t.Fatal(err)
		}
		for _, cnt := range []uint64{0, 1, count, 2*count - 1, 2*count + 1, 258} {
			if !errors.Is(m.recheck(ctx, c.d, cnt), f.ErrCorrupt) {
				t.Fatal(cnt)
			}
		}
		stop, cancel := context.WithCancel(ctx)
		cancel()
		if !errors.Is(m.recheck(stop, c.d, 2*count), context.Canceled) {
			t.Fatal("cancel")
		}
		var limit v4DirMap
		for j := 0; j < 64; j++ {
			if err := limit.remember(int64(j+1)*size, raw[:size]); err != nil {
				t.Fatal(err)
			}
		}
		if !errors.Is(limit.remember(size, raw[:size]), f.ErrBudget) || len(limit.pages) != 64 {
			t.Fatal("map budget")
		}
		fmt.Println("XF07w mapping", 2*count, len(m.pages), changes, 3, len(limit.pages))
	}
	cases := 0
	flip := func(b []byte, off int) {
		b[off] ^= 1
		_, _, e := attempt(ctx, nil)
		b[off] ^= 1
		if e == nil {
			t.Fatal("accepted change", off)
		}
		cases++
	}
	for _, k := range []int{1, 3, 11, 4 + 4*8 + 7} {
		flip(root, k)
	}
	for _, k := range []int{branch, left, right} {
		for _, off := range []int{3, 5, 7, 15, 23} {
			flip(raw, k*size+off)
		}
		if _, _, e := attempt(ctx, nil, f.Span{Offset: int64(k*size + 9), Length: 1}); !errors.Is(e, f.ErrGap) {
			t.Fatal(k, e)
		}
		cases++
	}
	flip(top, 7)
	flip(top, 15)
	flip(top, 8*cap+7)
	flip(top, 8*(cap+1)+7)
	for _, k := range []int{left, right} {
		flip(raw, k*size+24+6)
		flip(raw, k*size+24+15)
		flip(raw, k*size+24+16+6)
	}
	for _, ptr := range []uint64{0, branch, first, 512 + 300, 3 * 512, math.MaxUint64} {
		put(top[8*(cap+1):], ptr)
		if _, _, e := attempt(ctx, nil); e == nil {
			t.Fatal("invalid or repeated page", ptr)
		}
		cases++
	}
	put(top[8*(cap+1):], second)
	for _, mut := range []func(*v4Census){
		func(a *v4Census) { a.d.groups[1].extents = []region{{17, 18}} },
		func(a *v4Census) { a.d.groups[1].system = []region{{18, 19}} },
		func(a *v4Census) { a.d.groups[2].spaceOK = false },
		func(a *v4Census) { a.d.groups[2].extents = []region{{129, 130}} },
		func(a *v4Census) { a.d.groups[0].system = []region{{120, 122}} },
	} {
		if _, _, err := attempt(ctx, mut); err == nil {
			t.Fatal("conflicting page accepted")
		}
		cases++
	}
	if _, _, e = attempt(ctx, func(a *v4Census) { a.n = 1 << 22 }); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e = attempt(stop, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, n, e = attempt(ctx, nil); e != nil || n != 2*count+3 {
		t.Fatal(n, e)
	}
	fmt.Println("IX02f synthetic", 2*count, 3, cases)
}
