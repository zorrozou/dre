package ext4

import (
	"context"
	"errors"
	"testing"
)

func TestFilledReservation(t *testing.T) {
	const block = 4096
	const size = 4*block - 31
	for _, mask := range []uint8{1, 2, 4} {
		a, b, c := reservationEdit(7, size, mask), reservationEdit(8, size, 0), reservationEdit(9, size, 0)
		now := sampleOpenExtent(0, 9)
		now.dtime = 50
		live := a
		live.links = 1
		o := closedOrphan{blockSize: block, last: c, latest: 2, unlink: 7, release: 1}
		for i, row := range []inode{c, b, b, a} {
			if !o.observe(now, row, []int{2, 4, 5, 7}[i]) {
				t.Fatal("observe", mask, i)
			}
		}
		m, ok := committedEditRoot(live, block)
		if !ok || !o.confirmEdits(live, now) {
			t.Fatal("edit proof", mask)
		}
		changes := o.reservationFills(live, block, m)
		if len(changes) != 1 || changes[0].order != 5 || changes[0].run != m.runs[mask/2] {
			t.Fatal("conversion", mask, changes)
		}
		d := &disk{}
		d.block, d.bpg, d.blocks = block, 32768, 32768
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if !errors.Is(o.verifyOpenBlocks(ctx, d, nil, live, 8), context.Canceled) {
			t.Fatal("cancellation")
		}
		for i, change := range []func(*closedOrphan){
			func(x *closedOrphan) { x.edits = 1 },
			func(x *closedOrphan) { x.latest = 1 },
			func(x *closedOrphan) { x.unlink = 6 },
			func(x *closedOrphan) { x.release = 2 },
			func(x *closedOrphan) { x.revisions[1].in = a },
			func(x *closedOrphan) { x.revisions[2].in = a; x.revisions[1].in = a },
			func(x *closedOrphan) { x.revisions[3].in = b },
			func(x *closedOrphan) { x.revisions[2].order = 2 },
			func(x *closedOrphan) { x.revisions[2].in = c },
			func(x *closedOrphan) { x.revisions[2].in = reservationEdit(8, size-1, 0) },
			func(x *closedOrphan) { v := reservationEdit(8, size, 0); v.bytes[72] ^= 1; x.revisions[2].in = v },
			func(x *closedOrphan) {
				v := reservationEdit(8, size, 0)
				le.PutUint32(v.bytes[16:], 39)
				x.revisions[2].in = v
			},
		} {
			altered := o
			altered.revisions = append([]openRevision(nil), o.revisions...)
			change(&altered)
			if len(altered.reservationFills(live, block, m)) != 0 {
				t.Fatal("accepted", mask, i)
			}
		}
	}
}

func TestFilledReservationMerge(t *testing.T) {
	m := editLayout{n: 4, blocks: 5, runs: [4]editRun{{0, 200, 1}, {1, 201, 2}, {3, 203, 1}, {4, 204, 1}}, reserved: [4]bool{false, true}}
	final := editLayout{n: 2, blocks: 5, runs: [4]editRun{{0, 200, 4}, {4, 204, 1}}}
	if r, ok := m.fills(final); !ok || r != m.runs[1] {
		t.Fatal("continuous", r)
	}
	for _, bad := range []editLayout{
		{n: 3, blocks: 5, runs: [4]editRun{{0, 200, 1}, {1, 201, 2}, {3, 203, 2}}},
		{n: 2, blocks: 5, runs: [4]editRun{{0, 200, 2}, {2, 202, 3}}},
		{n: 2, blocks: 5, runs: [4]editRun{{0, 200, 4}, {4, 205, 1}}},
		{n: 2, blocks: 5, runs: [4]editRun{{0, 200, 4}, {5, 204, 1}}},
		{n: 2, blocks: 5, runs: [4]editRun{{0, 200, 4}, {4, 204, 1}}, reserved: [4]bool{true}},
		{n: 1, blocks: 4, runs: [4]editRun{{0, 200, 4}}},
		{}, m,
	} {
		if _, ok := m.fills(bad); ok {
			t.Fatal("unsupported", bad)
		}
	}
	for _, bad := range []int64{0, -1, 4, maxOrphanBlocks + 1} {
		a, b := m, final
		a.blocks, b.blocks = bad, bad
		if _, ok := a.fills(b); ok {
			t.Fatal("total", bad)
		}
	}
}

// Generate independently partitioned before and after roots. Compare each
// block and each disappeared boundary, not the production run iterator.
func FuzzFilledReservation(f *testing.F) {
	f.Add(uint8(3), uint8(2), uint8(0), uint8(0), uint8(0), uint16(0))
	f.Add(uint8(2), uint8(4), uint8(5), uint8(12), uint8(8), uint16(91))
	f.Add(uint8(4), uint8(1), uint8(7), uint8(0), uint8(0), uint16(238))
	f.Fuzz(func(t *testing.T, n, mask, split, holes, shift uint8, lens uint16) {
		a := editLayout{n: 2 + int(n%3)}
		b := editLayout{}
		logical, addr := int64(1), int64(113)
		var want editRun
		reserved := 0
		for i := 0; i < a.n; i++ {
			count := int64(1 + ((lens >> (2 * i)) & 3))
			a.runs[i] = editRun{logical, addr, count}
			a.blocks += count
			if mask&(1<<i) != 0 {
				a.reserved[i] = true
				reserved++
				want = a.runs[i]
			}
			if i == 0 || split&(1<<(i-1)) != 0 {
				b.runs[b.n] = editRun{logical, addr + int64((shift>>i)&1), count}
				b.n++
			} else {
				b.runs[b.n-1].count += count
			}
			b.blocks += count
			logical += count + int64((holes>>i)&1)
			addr += count + int64((holes>>(i+4))&1)
		}
		good := reserved == 1
		owner := map[int64]int64{}
		for _, r := range a.runs[:a.n] {
			for j := int64(0); j < r.count; j++ {
				owner[r.logical+j] = r.start + j
			}
		}
		for _, r := range b.runs[:b.n] {
			for j := int64(0); j < r.count; j++ {
				if owner[r.logical+j] != r.start+j {
					good = false
				}
			}
			boundaries := 0
			for _, part := range a.runs[:a.n] {
				if part.logical >= r.logical && part.logical < r.logical+r.count {
					boundaries++
				}
			}
			if boundaries > 1 && (want.logical < r.logical || want.logical >= r.logical+r.count) {
				good = false
			}
		}
		got, ok := a.fills(b)
		if ok != good || ok && got != want {
			t.Fatal(a, b, got, ok, good)
		}
	})
}
