package ext4

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func edgeEdit(head uint32, tail int64, rev uint32) inode {
	n := (int64(head)+2)*4096 + tail
	x := sampleOpenExtent(n, rev)
	le.PutUint32(x.bytes[28:], 16)
	le.PutUint32(x.bytes[52:], head)
	le.PutUint16(x.bytes[56:], 2)
	return x
}

func TestSparseBoundaryRules(t *testing.T) {
	for _, pair := range [][2]int64{{7, 0}, {0, 1}, {2, 12001}, {509, 4096}} {
		head, tail := uint32(pair[0]), pair[1]
		live := edgeEdit(head, tail, 5)
		m, ok := writtenEditRoot(live, 4096)
		a, b := m.boundaries(live, 4096)
		if !ok || m.n != 1 || m.blocks != 2 || a != int64(head)*4096 || b != tail || !needsGroupProof(live) {
			t.Fatal(pair, m, a, b)
		}
		if _, ok := readEditLayout(live, 4096); ok {
			t.Fatal("accepted as variable-length root")
		}
		if _, _, ok := editSpan(live, 4096); ok {
			t.Fatal("single span")
		}
		now := sampleOpenExtent(0, 7)
		now.dtime = 42
		le.PutUint32(now.bytes[52:], head)
		last := edgeEdit(head, tail, 7)
		o := closedOrphan{last: last, latest: 1, unlink: 3, release: 0}
		for i, x := range []inode{last, edgeEdit(head, tail, 6), live} {
			if !o.observe(now, x, i+1) {
				t.Fatal("observe", i)
			}
		}
		live.links = 1
		if !o.confirmEdits(live, now) || !o.fragmented(live) {
			t.Fatal("proof", pair)
		}
		d := &disk{}
		d.block, d.bpg, d.blocks = 4096, 32768, 32768
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if !errors.Is(o.verifyOpenBlocks(ctx, d, nil, live, 4), context.Canceled) {
			t.Fatal("no cancellation")
		}
		for i := range 6 {
			next := live
			next.bytes = bytes.Clone(live.bytes)
			switch i {
			case 0:
				next.size++
			case 1:
				le.PutUint32(next.bytes[52:], head+1)
			case 2:
				le.PutUint16(next.bytes[56:], 0x8002)
			case 3:
				le.PutUint32(next.bytes[60:], 201)
			case 4:
				le.PutUint32(next.bytes[28:], 17)
			case 5:
				le.PutUint32(next.bytes[52:], ^uint32(0))
			}
			if m.fixedRevision(live, next, 4096) {
				t.Fatalf("changed root %d", i)
			}
		}
		for _, field := range []int{52, 56, 60, 64, 80, 99} {
			bad := now
			bad.bytes = bytes.Clone(now.bytes)
			bad.bytes[field] ^= 64
			if o.confirmEdits(live, bad) {
				t.Fatalf("changed terminal byte %d", field)
			}
		}
	}
	for _, v := range []inode{edgeEdit(510, 1, 6), edgeEdit(511, 0, 6), edgeEdit(0, 511*4096, 6)} {
		if _, ok := writtenEditRoot(v, 4096); ok {
			t.Fatal("excess logical size")
		}
	}
}

func FuzzSparseBoundaryRoot(f *testing.F) {
	f.Add(uint32(2), int64(3000), uint16(2))
	f.Add(uint32(510), int64(1), uint16(2))
	f.Add(^uint32(0), int64(0), uint16(0x8002))
	f.Fuzz(func(t *testing.T, head uint32, tail int64, run uint16) {
		if tail < 0 || tail > 1<<28 {
			return
		}
		v := edgeEdit(head, tail, 6)
		le.PutUint16(v.bytes[56:], run)
		m, ok := writtenEditRoot(v, 4096)
		want := run == 2 && (v.size-1)/4096+1 <= maxOrphanBlocks
		if ok != want {
			t.Fatalf("head %d tail %d run %d ok %v", head, tail, run, ok)
		}
		if ok {
			a, b := m.boundaries(v, 4096)
			if a != int64(head)*4096 || tail != b || m.blocks != 2 || !m.fixedRevision(v, v, 4096) {
				t.Fatal(m, a, b)
			}
		}
	})
}

func TestSparseBoundaryGrouped(t *testing.T) {
	o := closedOrphan{blockSize: 4096}
	x := sparseEdit(3, 2)
	x.size += 4096
	y := x
	y.bytes = bytes.Clone(x.bytes)
	set := func(n uint32) { le.PutUint32(y.bytes[36:], 12+n); le.PutUint32(y.bytes[16:], 43) }
	for i := uint32(0); i <= 5; i++ {
		set(i)
		if o.blockProgress(x, y) != (i > 0 && i <= 3) {
			t.Fatalf("step %d", i)
		}
	}
	set(2)
	if (&closedOrphan{}).blockProgress(x, y) {
		t.Fatal("missing block size")
	}
	z := x
	z.size -= 4096
	y.size = z.size
	if o.blockProgress(z, y) {
		t.Fatal("no boundary")
	}
	y.size = x.size
	for _, offset := range []int{52, 56, 60, 64, 68, 72, 76, 80, 84, 28, 36, 104} {
		y.bytes[offset] ^= 64
		if o.blockProgress(x, y) {
			t.Fatal("changed", offset)
		}
		y.bytes[offset] ^= 64
	}
	if o.blockProgress(edgeEdit(1, 0, 4), edgeEdit(1, 0, 6)) {
		t.Fatal("single run")
	}
}
