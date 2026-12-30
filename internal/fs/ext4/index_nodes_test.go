package ext4

import (
	"context"
	"errors"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func testIndexNode(d *disk, in inode, first, key, next uint32) []byte {
	p := make([]byte, d.block)
	le.PutUint16(p[4:], uint16(d.block))
	n := uint16((d.block - 8) / 8)
	if d.metadata {
		n--
	}
	le.PutUint16(p[8:], n)
	le.PutUint16(p[10:], 2)
	le.PutUint32(p[12:], first)
	le.PutUint32(p[16:], key)
	le.PutUint32(p[20:], next)
	if d.metadata {
		le.PutUint32(p[len(p)-4:], rawCRC(rawCRC(in.seed, p[:24]), p[len(p)-8:]))
	}
	return p
}

func TestIndexLayout(t *testing.T) {
	for _, size := range []int{1024, 2048, 4096, 65536} {
		for _, metadata := range []bool{false, true} {
			d, in, root := testRoot(size, metadata)
			read := func(uint32) ([]byte, error) { t.Fatal("unexpected leaf read"); return nil, nil }
			if got, e := d.indexLayout(root, in, 2, read); e != nil || !slices.Equal(got, []indexRole{indexRoot, indexLeaf, indexLeaf}) {
				t.Fatal(got, e)
			}
			in.size = 15 * d.block
			root[30] = 2
			if metadata {
				clear(root[size-4:])
				le.PutUint32(root[size-4:], rawCRC(rawCRC(in.seed, root[:48]), root[size-8:]))
			}
			if got, e := d.indexLayout(root, in, 2, read); got != nil || !errors.Is(e, f.ErrCorrupt) {
				t.Fatal("missing large_dir", got, e)
			}
			d.largeDir = true
			nodes := map[uint32][]byte{
				2: testIndexNode(d, in, 3, 5, 4), 1: testIndexNode(d, in, 5, 13, 6),
				3: testIndexNode(d, in, 7, 5, 8), 4: testIndexNode(d, in, 9, 5, 10),
				5: testIndexNode(d, in, 11, 11, 12), 6: testIndexNode(d, in, 13, 15, 14),
			}
			calls := 0
			read = func(n uint32) ([]byte, error) {
				calls++
				p, ok := nodes[n]
				if !ok {
					t.Fatalf("read non-node %d", n)
				}
				return p, nil
			}
			got, e := d.indexLayout(root, in, 2, read)
			if e != nil || len(got) != 15 || calls != 6 {
				t.Fatal(size, metadata, got, calls, e)
			}
			for i, role := range got {
				if i == 0 && role != indexRoot || i >= 1 && i <= 6 && role != indexNode || i >= 7 && role != indexLeaf {
					t.Fatal(i, role)
				}
			}
			for _, fail := range []error{f.ErrBudget, f.ErrRange, f.ErrGap, context.Canceled} {
				got, e = d.indexLayout(root, in, 2, func(n uint32) ([]byte, error) {
					if n == 6 {
						return nil, fail
					}
					return read(n)
				})
				if got != nil || e != fail {
					t.Fatal(fail, got, e)
				}
			}
			for _, bad := range [][]byte{nil, nodes[6][:size-1], testIndexNode(d, in, 13, 11, 14), testIndexNode(d, in, 1, 15, 14), testIndexNode(d, in, 7, 15, 14), testIndexNode(d, in, 13, 15, 15)} {
				nodes[6] = bad
				if got, e = d.indexLayout(root, in, 2, read); got != nil || !errors.Is(e, f.ErrCorrupt) {
					t.Fatal(size, metadata, got, e)
				}
			}
		}
	}
}

func FuzzIndexLayout(fz *testing.F) {
	for _, metadata := range []bool{false, true} {
		d, in, _ := testRoot(1024, metadata)
		fz.Add(testIndexNode(d, in, 3, 4, 4), metadata)
	}
	fz.Fuzz(func(t *testing.T, b []byte, metadata bool) {
		if len(b) > 65536 {
			return
		}
		d, in, p := testRoot(1024, metadata)
		in.size = d.block * 7
		p[30] = 1
		if metadata {
			clear(p[1020:])
			le.PutUint32(p[1020:], rawCRC(rawCRC(in.seed, p[:48]), p[1016:]))
		}
		calls := 0
		got, e := d.indexLayout(p, in, 2, func(n uint32) ([]byte, error) {
			calls++
			if n == 2 {
				return b, nil
			}
			if n != 1 {
				t.Fatalf("unexpected node %d", n)
			}
			return testIndexNode(d, in, 5, 11, 6), nil
		})
		if e != nil {
			if got != nil {
				t.Fatal("partial layout")
			}
			return
		}
		if calls != 2 || !slices.Equal(got, []indexRole{indexRoot, indexNode, indexNode, indexLeaf, indexLeaf, indexLeaf, indexLeaf}) || d.nodeCount(b, in.seed) != 2 || u32(b, 16) > 8 {
			t.Fatal(got, calls)
		}
	})
}
