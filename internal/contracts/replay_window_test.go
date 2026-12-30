package contracts

import (
	"math"
	"slices"
	"testing"
)

func testWindow() ReplayWindow {
	return ReplayWindow{Bits: 32, First: math.MaxUint32, Last: 0, Count: 2, RingStart: 1, RingEnd: 11, Head: 4,
		Recent: []ReplayCommit{{Sequence: 0, Start: 1, Commit: 3, Blocks: 3, Writes: 1}, {Sequence: math.MaxUint32, Start: 9, Commit: 10, Blocks: 2, Revocations: 2}}}
}

func TestReplayWindow(t *testing.T) {
	base := testWindow()
	if !base.Valid() || (*ReplayWindow)(nil).Valid() {
		t.Fatal(base)
	}
	for i, alter := range []func(*ReplayWindow){
		func(w *ReplayWindow) { w.Bits = 0 }, func(w *ReplayWindow) { w.Bits = 65 }, func(w *ReplayWindow) { w.Bits = 31 },
		func(w *ReplayWindow) { w.Recent = nil }, func(w *ReplayWindow) { w.Last = 1 }, func(w *ReplayWindow) { w.Count = 0 },
		func(w *ReplayWindow) { w.First++ }, func(w *ReplayWindow) { w.RingStart = 12 }, func(w *ReplayWindow) { w.RingEnd = 10 },
		func(w *ReplayWindow) { w.Head = 2 }, func(w *ReplayWindow) { w.Head = 0 },
		func(w *ReplayWindow) { w.Recent[0].Sequence++ }, func(w *ReplayWindow) { w.Recent[0].Start = 9 },
		func(w *ReplayWindow) { w.Recent[0].Writes = 3 }, func(w *ReplayWindow) { w.Recent[1].Blocks = 0 },
		func(w *ReplayWindow) { w.Recent[1].Start = 10; w.Recent[1].Blocks = 1 },
		func(w *ReplayWindow) { w.Recent[1].Start = 3; w.Recent[1].Blocks = 8 },
		func(w *ReplayWindow) { w.Recent = append(w.Recent, w.Recent[0]) },
	} {
		w := base
		w.Recent = slices.Clone(base.Recent)
		alter(&w)
		if w.Valid() {
			t.Fatal(i, w)
		}
	}
	base.Bits = 64
	base.Recent[1].Sequence = math.MaxUint64
	base.First = math.MaxUint64
	if !base.Valid() {
		t.Fatal("wrapped 64 bit")
	}
}

func FuzzReplayWindow(fz *testing.F) {
	fz.Add(uint64(math.MaxUint64), uint32(190), byte(66), byte(32))
	fz.Add(uint64(0), uint32(1), byte(1), byte(64))
	fz.Fuzz(func(t *testing.T, seq uint64, start uint32, n, bits byte) {
		count := uint32(n%127) + 1
		bits = bits%58 + 7
		mask := uint64(math.MaxUint64) >> (64 - bits)
		offset := start % 512
		w := ReplayWindow{RingStart: 2, RingEnd: 514, Head: offset + 2, Bits: bits, Count: count, Last: seq & mask}
		for i := uint32(0); i < count; i++ {
			tail := (offset+511)%512 + 2
			offset = (offset + 509) % 512
			if i < MaxReplayDetails {
				w.Recent = append(w.Recent, ReplayCommit{Sequence: seq & mask, Start: offset + 2, Commit: tail, Blocks: 3, Writes: 1})
			}
			w.First = seq & mask
			seq--
		}
		if !w.Valid() {
			t.Fatal(w)
		}
		i := int(n) % len(w.Recent)
		w.Recent[i].Sequence++
		if w.Valid() {
			t.Fatal("sequence change")
		}
		w.Recent[i].Sequence--
		w.Recent[i].Blocks++
		if w.Valid() {
			t.Fatal("length change")
		}
	})
}
