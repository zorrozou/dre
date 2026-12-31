package xfs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The two branches are intentionally out of physical and logical order.
// A hash shared by two leaves also straddles the branch boundary.
func depthFixture(size int) (v4DirectoryBlocks, map[int64][]byte) {
	m, pages := nodeFixture(size)
	s := int64(size)
	root := pages[m.root]
	left, right := u32(root, 20), u32(root, 28)
	be.PutUint16(root[14:], 2)
	a, b := uint32((v4LeafOffset+5*s)/512), uint32((v4LeafOffset+4*s)/512)
	be.PutUint32(root[20:], a)
	be.PutUint32(root[28:], b)
	for i, id := range []uint32{a, b} {
		pos := int64(8-i) * s
		m.children[int64(id)*512] = pos
		p := make([]byte, size)
		pages[pos] = p
		be.PutUint16(p[8:], 0xfebe)
		be.PutUint16(p[12:], 1)
		be.PutUint16(p[14:], 1)
		if i == 0 {
			be.PutUint32(p, b)
			be.PutUint32(p[16:], 12)
			be.PutUint32(p[20:], left)
		} else {
			be.PutUint32(p[4:], a)
			be.PutUint32(p[16:], 14)
			be.PutUint32(p[20:], right)
		}
	}
	return m, pages
}

func TestV4DirectoryDepth(t *testing.T) {
	var changed, missing, short int
	for _, size := range []int{512, 1024, 4096, 8192, 65536} {
		ctx := t.Context()
		s := int64(size)
		m, pages := depthFixture(size)
		var reads []int64
		read := func(pos int64) ([]byte, error) {
			if pos == m.root || pages[pos] == nil {
				t.Fatal("unobserved", pos)
			}
			reads = append(reads, pos)
			if len(reads) > 5 {
				t.Fatal("read limit")
			}
			return pages[pos], nil
		}
		decode := func() (v4LeafIndex, error) {
			reads = nil
			return decodeV4Node(ctx, m, 512, pages[m.root], read)
		}
		r, err := decode()
		if err != nil || len(reads) != 5 || reads[0] != 8*s || reads[1] != 7*s || reads[2] != m.free || r.node == nil || len(r.node.Branches) != 2 || r.ref.NodeBranches != 2 || r.ref.NodeLeaves != 2 || r.keys.leaves[12] != 2 || !r.keys.stale[12] {
			t.Fatal(size, err)
		}
		for _, pos := range []int64{m.root, 8 * s, 7 * s, 5 * s, 6 * s} {
			for _, offset := range []int{0, 4, 8, 10, 12, 14, 16, 20} {
				pages[pos][offset] ^= 128
				if r, e := decode(); e == nil || r.node != nil {
					t.Fatal("accepted", pos, offset, e)
				}
				pages[pos][offset] ^= 128
				changed++
			}
		}
		for _, pos := range []int64{8 * s, 7 * s, 5 * s, 6 * s, m.free} {
			original := pages[pos]
			reads = nil
			_, e := decodeV4Node(ctx, m, 512, pages[m.root], func(p int64) ([]byte, error) {
				if p == pos {
					return nil, f.ErrGap
				}
				return read(p)
			})
			if !errors.Is(e, f.ErrGap) {
				t.Fatal("read failure", e)
			}
			missing++
			pages[pos] = original[:len(original)-1]
			if _, e = decode(); e == nil {
				t.Fatal("short")
			}
			pages[pos] = original
			short++
		}
		for _, p := range []int64{m.root, 8 * s, 7 * s} {
			v := pages[p]
			saved := u32(v, 20)
			for _, id := range []uint32{0, u32(pages[m.root], 28), uint32(v4LeafOffset / 512), uint32(v4FreeOffset / 512), uint32((v4LeafOffset + 9*s) / 512)} {
				be.PutUint32(v[20:], id)
				if _, e := decode(); e == nil || len(reads) > 2 {
					t.Fatal("bad link", e, reads)
				}
				changed++
			}
			be.PutUint32(v[20:], saved)
		}
		last := pages[7*s]
		prev := u32(last, 20)
		be.PutUint32(last[20:], u32(pages[8*s], 20))
		if _, e := decode(); e == nil || len(reads) != 2 {
			t.Fatal("cross-branch duplicate")
		}
		be.PutUint32(last[20:], prev)
		changed++
		m.children[v4LeafOffset+9*s] = 9 * s
		if _, e := decode(); e == nil || len(reads) != 2 {
			t.Fatal("uncovered child")
		}
		delete(m.children, v4LeafOffset+9*s)
		changed++
		for stopAt := 1; stopAt <= 5; stopAt++ {
			reads = nil
			stopped, cancel := context.WithCancel(ctx)
			_, e := decodeV4Node(stopped, m, 512, pages[m.root], func(pos int64) ([]byte, error) {
				p, err := read(pos)
				if len(reads) == stopAt {
					cancel()
				}
				return p, err
			})
			cancel()
			if !errors.Is(e, context.Canceled) || len(reads) != stopAt {
				t.Fatal("cancellation", stopAt, e, len(reads))
			}
		}
	}
	fmt.Println("XF07y depth", 5, changed, missing, short, 25)
}

func FuzzV4DirectoryDepth(fz *testing.F) {
	fz.Add(uint8(1), uint16(18), []byte{1, 2, 3})
	fz.Add(uint8(0), uint16(14), []byte{0, 2})
	fz.Add(uint8(4), uint16(16), []byte{0xff})
	fz.Fuzz(func(t *testing.T, part uint8, start uint16, data []byte) {
		if len(data) > 512 {
			return
		}
		m, raw := depthFixture(512)
		offsets := []int64{m.root, 4096, 3584, m.free, 2560, 3072}
		copy(raw[offsets[int(part)%len(offsets)]][int(start)%512:], data)
		seen := make(map[int64]bool)
		r, e := decodeV4Node(t.Context(), m, 512, raw[m.root], func(p int64) ([]byte, error) {
			if p == m.root || seen[p] || raw[p] == nil || len(seen) >= 5 {
				t.Fatal("unaccounted route", p)
			}
			seen[p] = true
			return raw[p], nil
		})
		if e == nil && (len(seen) != 5 || r.node == nil || r.ref.NodeBranches != 2 || r.ref.NodeLeaves != 2 || r.ref.Entries-r.ref.Stale < 2) {
			t.Fatal("partial output", r)
		}
	})
}
