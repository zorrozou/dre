package ext4

import (
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestIndexGroupCheck(t *testing.T) {
	var state indexGroup
	reads := 0
	var triplets []int64
	// Hold back one different bit in each snapshot, far away from the
	// first bit. A hit must recheck each bit, even on the same page.
	read := func(group int64, i int) ([]byte, error) {
		if i != reads%3 {
			t.Fatal("order", i, reads)
		}
		reads++
		if i == 0 {
			triplets = append(triplets, group)
		}
		bits := []byte{0xff, 0xff, 0xff}
		bits[2] &^= 1 << i
		return bits, nil
	}
	for _, g := range []int64{0, 1, 0, 3} {
		for _, id := range []int64{0, 4, 11, 15, 22, 23} {
			if e := state.check(g, id, read); e != nil {
				t.Fatal(g, id, e)
			}
		}
		for _, id := range []int64{-1, 16, 17, 18, 24, 1 << 62} {
			if e := state.check(g, id, read); e != f.ErrCorrupt {
				t.Fatal(g, id, e)
			}
		}
	}
	if reads != 12 || len(triplets) != 4 || triplets[0] != 0 || triplets[1] != 1 || triplets[2] != 0 || triplets[3] != 3 {
		t.Fatal(reads, triplets)
	}
}

func TestIndexGroupFailure(t *testing.T) {
	for cut := 0; cut < 3; cut++ {
		var state indexGroup
		step := 0
		check := func(id int64, fail bool) error {
			return state.check(id, 1, func(g int64, index int) ([]byte, error) {
				step++
				if fail && index == cut {
					return nil, f.ErrGap
				}
				return []byte{byte(g + 1)}, nil
			})
		}
		if check(1, false) != nil || check(2, true) != f.ErrGap || check(1, false) != nil || step != 4+cut {
			t.Fatal("partial replacement", cut, step)
		}
		if check(2, false) != nil || step != 7+cut {
			t.Fatal("missed retry", cut, step)
		}
		if check(3, false) != f.ErrCorrupt {
			t.Fatal("retained stale bit", cut)
		}
	}
}

func FuzzIndexGroup(fuzz *testing.F) {
	fuzz.Add([]byte{7, 0, 0, 1, 0, 2, 3, 7, 9, 3}, uint64(0xffffffff), uint64(0), uint64(9))
	fuzz.Add([]byte{0, 63, 127, 191, 255}, ^uint64(0), ^uint64(0), ^uint64(0))
	fuzz.Fuzz(func(t *testing.T, steps []byte, a, b, c uint64) {
		if len(steps) > 256 {
			return
		}
		var state indexGroup
		words := [3]uint64{a, b, c}
		read := func(g int64, i int) ([]byte, error) {
			var bits [8]byte
			word := words[i] ^ uint64(g)
			for k := range bits {
				bits[k] = byte(word >> uint(8*k))
			}
			return bits[:], nil
		}
		for _, step := range steps {
			g, bit := step>>6, step%64
			present := (a^uint64(g))&(b^uint64(g))&(c^uint64(g))&(uint64(1)<<bit) != 0
			if (state.check(int64(g), int64(bit), read) == nil) != present {
				t.Fatal("map mismatch", g, bit)
			}
		}
	})
}
