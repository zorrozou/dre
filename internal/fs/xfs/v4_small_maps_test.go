package xfs

import (
	"context"
	"errors"
	"fmt"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"math"
	"testing"
)

// Build the independent boundary bottom-up. A layer with 2 or more
// pages needs at least half of the slots in every page. A single page
// may have just one entry.
func TestV4SmallMapBounds(t *testing.T) {
	cases := 0
	for _, block := range []int64{512, 1024, 2048, 4096, 8192, 16384, 32768, 65536} {
		minSlots := int((block - 24) / 32)
		var top uint32
		// Check every number against the first over-budget fanout. This
		// enumerates valid arities independently of the capture function.
		for n := 2; n <= 2048; n++ {
			nodes, total := n, 0
			for level := 0; level < 10; level++ {
				capacity := 1
				for (capacity+1)*minSlots <= nodes {
					capacity++
				}
				total += capacity
				nodes = capacity
			}
			allow := total <= 64
			if got := canCaptureV4Map(block, uint32(n)); got != allow {
				t.Fatal(block, n, got, total)
			}
			if n <= 257 && !allow {
				t.Fatal("lost supported range", block, n)
			}
			if allow {
				top = uint32(n)
			}
			cases++
		}
		bound := map[int64]uint32{512: 809, 1024: 1735}[block]
		if bound == 0 {
			bound = 2048
		}
		if top != bound || canCaptureV4Map(block, top+1) {
			t.Fatal(block, top, bound)
		}
	}
	for _, b := range []int64{-1, 0, 256, 768, 4097, 131072, math.MaxInt64} {
		if canCaptureV4Map(b, 258) {
			t.Fatal(b)
		}
	}
	for _, n := range []uint32{0, 1, 2049, math.MaxUint32} {
		if canCaptureV4Map(1024, n) {
			t.Fatal(n)
		}
	}
	fmt.Println("XF07z.1 limits", cases, 809, 1735, 2048)
}

func TestV4SmallMapRecheck(t *testing.T) {
	d := &disk{geometry: geometry{block: 1024}}
	m := v4DirMap{records: make([]byte, 1736*16), pages: []f.DirectoryMapPage{{}}}
	for _, n := range []uint64{1736, 2049, 1<<32 + 1736, math.MaxUint64} {
		if e := m.recheck(t.Context(), d, n); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(n, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := m.recheck(ctx, d, 1736); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func FuzzV4SmallMapBounds(fz *testing.F) {
	fz.Add(uint8(1), uint16(1735))
	fz.Add(uint8(0), uint16(810))
	fz.Add(uint8(2), uint16(2048))
	fz.Fuzz(func(t *testing.T, shift uint8, n uint16) {
		b := int64(512) << (shift % 8)
		// Invert the occupancy inequality at each possible layer. Count
		// the total required numeric slots by repeated multiplication.
		per := uint64((b - 24) / 32)
		total := 0
		for copies, level := per, 0; level < 10; level++ {
			total += max(1, int(uint64(n)/copies))
			if copies <= math.MaxUint16 {
				copies *= per
			}
		}
		want := n >= 2 && n <= 2048 && total <= 64
		if got := canCaptureV4Map(b, uint32(n)); got != want {
			t.Fatal(b, n, total, got)
		}
	})
}
