package ext4

import (
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestAllocationTrail(t *testing.T) {
	a := allocationTrail{barrier: -1}
	if a.observe(-1, []byte{1}) == nil || a.observe(1, nil) == nil || a.observe(1<<20, []byte{1}) == nil {
		t.Fatal("invalid observation accepted")
	}
	buf := []byte{1, 2}
	if e := a.observe(2, buf); e != nil {
		t.Fatal(e)
	}
	buf[0] = 0
	if a.observe(3, buf[:1]) == nil || a.observe(2, buf) == nil || a.observe(0, buf) == nil {
		t.Fatal("different map size or non-increasing order")
	}
	if e := a.observe(5, buf); e != nil {
		t.Fatal(e)
	}
	buf[0] = 1
	if e := a.observe(8, buf); e != nil {
		t.Fatal(e)
	}
	if a.agrees(0, 9, true) || !a.agrees(0, 5, true) || !a.agrees(9, 10, true) || a.agrees(0, 3, false) || !a.agrees(0, 2, false) {
		t.Fatal("cycle or boundary")
	}
	a.barrier = 7
	if a.agrees(9, 8, true) || !a.agrees(9, 7, true) || a.agrees(-1, 4, false) || a.agrees(16, 1, false) || a.agrees(1, -1, false) {
		t.Fatal("barrier or range")
	}
}

func TestReplayAllocationBounds(t *testing.T) {
	s := &scanner{d: &disk{geometry: geometry{metadata: true, ipg: 8, block: 1024, groups: 1}, groupsData: []group{{inodeMap: 4}}}}
	h := &history{pinned: true, index: jbd2.Index{Transactions: []jbd2.Transaction{{Sequence: 11}, {Sequence: 10}}}}
	for _, args := range [][3]int{{-1, 1, 1}, {1, 1, 1}, {0, -1, 1}, {0, 8, 1}, {0, 1, -1}, {0, 1, 2}} {
		if ok, e := s.stableAllocation(context.Background(), h, int64(args[0]), int64(args[1]), args[2], true); ok || !errors.Is(e, f.ErrRange) {
			t.Fatal(args, ok, e)
		}
	}
	h.revoked = map[uint64]int{4: 0}
	if ok, e := s.stableAllocation(context.Background(), h, 0, 0, 1, false); ok || e != nil {
		t.Fatal("revoked", ok, e)
	}
	h.revoked = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, e := s.stableAllocation(ctx, h, 0, 0, 1, false); ok || !errors.Is(e, context.Canceled) {
		t.Fatal(ok, e)
	}
}

// Compare out-of-order queries with a direct scan of every later
// bitmap. The first differing bit can be arbitrarily far from either
// endpoint and a repeated older value must not hide it.
func FuzzAllocationTrail(fz *testing.F) {
	fz.Add([]byte{0xff, 0, 0xfe, 1, 0xff, 0}, byte(0), byte(5), byte(1))
	fz.Add([]byte{1, 2, 1, 2}, byte(9), byte(0), byte(7))
	fz.Fuzz(func(t *testing.T, b []byte, bit, end, stop byte) {
		if len(b) < 2 || len(b) > 128 {
			return
		}
		pos := int64(bit % 16)
		order, barrier := int(end)%133, int(stop)%133-1
		a := allocationTrail{barrier: barrier}
		var observations []int
		for i := 0; i+1 < len(b); i += 2 {
			at := i + 1
			if barrier >= 0 && at >= barrier {
				break
			}
			if e := a.observe(at, b[i:i+2]); e != nil {
				t.Fatal(e)
			}
			observations = append(observations, i)
		}
		for _, limit := range []int{order, 132, 0, max(0, order-1), order + 1} {
			for _, used := range []bool{true, false} {
				want := barrier < 0 || limit <= barrier
				for _, i := range observations {
					if i+1 >= limit {
						break
					}
					want = want && ((b[i+int(pos/8)]&(1<<uint(pos%8)) != 0) == used)
				}
				if a.agrees(pos, limit, used) != want {
					t.Fatalf("position %d order %d barrier %d used %v", pos, limit, barrier, used)
				}
			}
		}
	})
}
