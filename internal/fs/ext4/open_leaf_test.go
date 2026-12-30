package ext4

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func editLeafFixture(unit int, n int, counter uint32) (inode, []byte) {
	v := sampleOpenExtent(int64(unit*n-17), counter)
	v.seed = 0x88cc3311
	clear(v.bytes[52:100])
	le.PutUint16(v.bytes[46:], 1)
	le.PutUint32(v.bytes[56:], 301)
	le.PutUint32(v.bytes[28:], uint32((n+1)*(unit/512)))
	b := make([]byte, unit)
	le.PutUint16(b, 0xf30a)
	le.PutUint16(b[2:], uint16(n))
	le.PutUint16(b[4:], uint16((unit-12)/12))
	for i := 0; i < n; i++ {
		at := 12 + 12*i
		le.PutUint32(b[at:], uint32(i))
		le.PutUint16(b[at+4:], 1)
		le.PutUint32(b[at+8:], uint32(800+3*i))
	}
	sealEditLeaf(v, b)
	return v, b
}

func sealEditLeaf(v inode, b []byte) {
	at := 12 + 12*((len(b)-12)/12)
	le.PutUint32(b[at:], rawCRC(v.seed, b[:at]))
}

func TestOpenLeafLayout(t *testing.T) {
	for _, unit := range []int{1024, 2048, 4096, 8192, 16384, 32768, 65536} {
		v, b := editLeafFixture(unit, 8, 6)
		runs, e := leafRevision(v, b, 4096)
		if e != nil || len(runs) != 8 || !leafPrefix(runs, runs) || !leafPrefix(runs[:7], runs) || leafPrefix(runs, runs[:7]) || leafPrefix(nil, runs) {
			t.Fatal(unit, e, runs)
		}
		for i, r := range runs {
			if r.logical != int64(i) || r.start != 800+3*int64(i) || r.count != 1 {
				t.Fatal(i, r)
			}
		}
		for _, n := range []int{0, 1, 8, 11, 12, 13, unit - 1} {
			if _, e := leafRevision(v, b[:n], 4096); e == nil {
				t.Fatal(n)
			}
		}
		for _, at := range []int{0, 2, 4, 6, 8, 12, 16, 17, 18, 24, 28, 32, 104} {
			bad := bytes.Clone(b)
			bad[at] ^= 1
			if _, e := leafRevision(v, bad, 4096); e == nil {
				t.Fatal(unit, at)
			}
			sealEditLeaf(v, bad)
			if r, e := leafRevision(v, bad, 4096); e == nil && (leafPrefix(r, runs) || leafPrefix(runs, r)) {
				t.Fatal(unit, at, r)
			}
		}
		for _, at := range []int{28, 42, 44, 46, 48, 52, 62, 104, 116, 118, 128} {
			bad := v
			bad.bytes = bytes.Clone(v.bytes)
			bad.bytes[at] ^= 1
			if _, e := leafRevision(bad, b, 4096); e == nil && (at != 128 || sameEditIdentity(v, bad)) {
				t.Fatal(unit, at)
			}
		}
		// The ninth slot is outside eh_entries. Rechecking its CRC
		// does not turn stale bytes into a ninth mapping.
		spare := bytes.Clone(b)
		spare[116] ^= 1
		sealEditLeaf(v, spare)
		if r, e := leafRevision(v, spare, 4096); e != nil || len(r) != 8 || !leafPrefix(r, runs) {
			t.Fatal("extra slot", unit)
		}
		v.seed++
		if _, e := leafRevision(v, b, 4096); e == nil {
			t.Fatal("generation")
		}
	}
	for _, n := range []int{4, maxOrphanBlocks, maxOrphanBlocks + 1} {
		v, b := editLeafFixture(8192, n, 1)
		if r, e := leafRevision(v, b, 4096); (e == nil) != (n == maxOrphanBlocks) || e != nil && len(r) != 0 {
			t.Fatal(n, e)
		}
	}
}

func TestOpenLeafSequence(t *testing.T) {
	a, _ := editLeafFixture(4096, 7, 2)
	b, _ := editLeafFixture(4096, 8, 3)
	c, _ := editLeafFixture(4096, 9, 4)
	now := sampleOpenExtent(0, 4)
	now.dtime = 99
	copy(now.bytes[52:100], a.bytes[52:100])
	live := a
	live.links = 1
	o := closedOrphan{blockSize: 4096, last: c, latest: 2, unlink: 4, release: 1}
	for i, row := range []inode{c, b, a} {
		if !o.observe(now, row, i+2) {
			t.Fatal(i)
		}
	}
	if !o.confirmEdits(live, now) || o.edits != 2 {
		t.Fatal("continuity")
	}
	for _, pos := range []int{42, 46, 52, 56, 63, 93} {
		altered := now
		altered.bytes = bytes.Clone(now.bytes)
		altered.bytes[pos] ^= 1
		if o.confirmEdits(live, altered) {
			t.Fatal("after release", pos)
		}
	}
	for _, pos := range []int{40, 46, 52, 56, 60, 62, 95} {
		altered := b
		altered.bytes = bytes.Clone(b.bytes)
		altered.bytes[pos] ^= 1
		if o.blockProgress(a, altered) {
			t.Fatal("pointer or identity", pos)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := o.verifyOpenBlocks(ctx, &disk{}, nil, live, 5); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := o.verifyOpenBlocks(t.Context(), &disk{}, nil, live, 5); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}

func FuzzOpenExtentLeaf(fz *testing.F) {
	_, seed := editLeafFixture(1024, 8, 2)
	fz.Add(seed)
	fz.Add([]byte{0x0a, 0xf3, 0xff, 0xff})
	fz.Add([]byte{})
	fz.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 2048 {
			return
		}
		v, b := editLeafFixture(1024, 8, 2)
		copy(b, data)
		sealEditLeaf(v, b)
		runs, e := leafRevision(v, b, 4096)
		if e != nil {
			if len(runs) > 0 {
				t.Fatal("partial layout")
			}
			return
		}
		var owned [4096]bool
		owned[301] = true
		var pos int64
		for _, r := range runs {
			if r.count <= 0 || r.logical != pos || r.start <= 0 || r.start > 4096-r.count {
				t.Fatal(r)
			}
			for i := r.start; i < r.start+r.count; i++ {
				if owned[i] {
					t.Fatal("overlap")
				}
				owned[i] = true
			}
			pos += r.count
		}
		if pos != 8 || !leafPrefix(runs, runs) {
			t.Fatal(pos)
		}
	})
}

// Keep the original single-page test cases on the same tree reader.
func leafRevision(v inode, b []byte, blocks int64) ([]editRun, error) {
	tree, e := readEditTree(context.Background(), v, int64(len(b)), blocks, func(int64) ([]byte, uint64, error) { return b, 1, nil })
	return tree.runs, e
}
