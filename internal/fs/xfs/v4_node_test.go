package xfs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func nodeFixture(size int) (v4DirectoryBlocks, map[int64][]byte) {
	step := int64(size)
	m := v4DirectoryBlocks{root: step, free: 2 * step, data: []int64{3 * step, 4 * step}, children: map[int64]int64{
		v4LeafOffset + 3*step: 5 * step, v4LeafOffset + step: 6 * step,
	}}
	pages := map[int64][]byte{}
	for _, pos := range []int64{step, 2 * step, 5 * step, 6 * step} {
		pages[pos] = make([]byte, size)
	}
	root, free, a, b := pages[step], pages[2*step], pages[5*step], pages[6*step]
	left, right := uint32((v4LeafOffset+3*step)/512), uint32((v4LeafOffset+step)/512)
	be.PutUint16(root[8:], 0xfebe)
	be.PutUint16(root[12:], 2)
	be.PutUint16(root[14:], 1)
	be.PutUint32(root[16:], 12)
	be.PutUint32(root[20:], left)
	be.PutUint32(root[24:], 14)
	be.PutUint32(root[28:], right)
	copy(free, "XD2F")
	be.PutUint32(free[8:], 2)
	be.PutUint32(free[12:], 2)
	be.PutUint16(free[16:], 16)
	be.PutUint16(free[18:], 24)
	be.PutUint32(a, right)
	be.PutUint32(b[4:], left)
	for i, p := range [][]byte{a, b} {
		be.PutUint16(p[8:], 0xd2ff)
		be.PutUint16(p[12:], 3)
		be.PutUint16(p[14:], 1)
		for j := 0; j < 3; j++ {
			be.PutUint32(p[16+j*8:], uint32(10+2*i+j))
			if j < 2 {
				be.PutUint32(p[20+j*8:], uint32(i*size/8+2+2*j))
			}
		}
	}
	return m, pages
}

func TestV4NodeIndex(t *testing.T) {
	faults := 0
	for _, size := range []int{512, 1024, 4096, 8192, 65536} {
		m, data := nodeFixture(size)
		ctx := t.Context()
		step := int64(size)
		root := data[m.root]
		var order []int64
		read := func(pos int64) ([]byte, error) {
			order = append(order, pos)
			if data[pos] == nil {
				t.Fatal("outside mapped set", pos)
			}
			return data[pos], nil
		}
		decode := func() (v4LeafIndex, error) { return decodeV4Node(ctx, m, 512, root, read) }
		r, e := decode()
		if e != nil || r.node == nil || r.ref.Entries != 6 || r.ref.Stale != 2 || r.ref.NodeLeaves != 2 || r.keys.leaves[12] != 2 || !r.keys.stale[12] ||
			r.owners[1][16] != 12 || r.best[1] != 24 || len(order) != 3 || order[0] != m.free || order[1] != 5*step || order[2] != 6*step {
			t.Fatal(size, r, e)
		}
		for _, pos := range []int64{m.root, m.free, 5 * step, 6 * step} {
			offsets := []int{0, 4, 8, 10, 12, 14, 16, 20, 24, 28}
			if pos == m.free {
				offsets = []int{0, 4, 8, 12, 17, 19}
			}
			if pos >= 5*step {
				offsets = append(offsets, 32, 36)
			}
			mask := byte(128)
			if pos == m.free {
				mask = 1
			}
			for _, i := range offsets {
				data[pos][i] ^= mask
				if _, e = decode(); e == nil {
					t.Fatal("accepted", size, pos, i)
				}
				data[pos][i] ^= mask
				faults++
			}
		}
		for _, pos := range []int64{m.free, 5 * step, 6 * step} {
			_, e = decodeV4Node(ctx, m, 512, root, func(p int64) ([]byte, error) {
				if p == pos {
					return nil, f.ErrGap
				}
				return read(p)
			})
			if !errors.Is(e, f.ErrGap) {
				t.Fatal("gap", e)
			}
			backup := data[pos]
			data[pos] = backup[:size-1]
			if _, e = decode(); e == nil {
				t.Fatal("short page")
			}
			data[pos] = backup
			faults += 2
		}
		// A referenced child which exists in isolation but duplicates
		// a slot in another child must also fail.
		b := data[6*step]
		be.PutUint32(b[20:], 2)
		if _, e = decode(); e == nil {
			t.Fatal("duplicate address")
		}
		be.PutUint32(b[20:], uint32(size/8+2))
		// No unobserved location may influence even the first metadata read.
		order = nil
		be.PutUint32(root[28:], uint32(v4LeafOffset/512+9))
		if _, e = decode(); e == nil || len(order) != 0 {
			t.Fatal("early route", order, e)
		}
		faults += 2
		stopped, stop := context.WithCancel(ctx)
		stop()
		if _, e = decodeV4Node(stopped, m, 512, root, read); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
	fmt.Println("XF07x node", 5, faults, "cancelled", 5)
}

func FuzzV4NodeRoutes(fz *testing.F) {
	fz.Add(uint8(0), uint16(24), []byte{8})
	fz.Add(uint8(1), uint16(17), []byte{0, 0})
	fz.Add(uint8(3), uint16(16), []byte{1})
	fz.Fuzz(func(t *testing.T, which uint8, where uint16, mut []byte) {
		if len(mut) > 512 {
			return
		}
		m, data := nodeFixture(512)
		pos := []int64{m.root, m.free, 2560, 3072}[which%4]
		copy(data[pos][int(where)%512:], mut)
		count := 0
		r, e := decodeV4Node(t.Context(), m, 512, data[m.root], func(pos int64) ([]byte, error) {
			count++
			if count > 3 || pos == m.root || data[pos] == nil {
				t.Fatal("unexpected read", pos, count)
			}
			return data[pos], nil
		})
		if e == nil && (count != 3 || r.node == nil || r.ref.NodeLeaves != 2 || r.ref.Entries-r.ref.Stale < 2) {
			t.Fatal("invalid success", r)
		}
	})
}
