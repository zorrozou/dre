package lvm2

import (
	"context"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestSeparateRows(t *testing.T) {
	const pe = 65536
	inputs := []string{"two", "one"}
	for _, tc := range []struct {
		name  string
		rows  map[string]int64
		delta int64
		pass  bool
	}{
		{"direct", nil, 0, true},
		{"aligned", map[string]int64{"one": 2 * pe, "two": 4 * pe}, 0, true},
		{"start", map[string]int64{"one": 2 * pe}, pe, false},
		{"other", map[string]int64{"two": 4 * pe}, pe, true},
		{"size", map[string]int64{"one": 8 * pe}, 0, false},
		{"unknown", map[string]int64{"three": 4096}, 0, false},
		{"negative", map[string]int64{"one": -1}, 0, false},
		{"zero", map[string]int64{"two": 0}, 0, false},
	} {
		p := siblingProofs(0, 4, 4, 2)
		p[0].Group.PVs[0].Start += tc.delta
		e := CheckSeparateRows(t.Context(), inputs, p, tc.rows)
		if (e == nil) != tc.pass || !tc.pass && !errors.Is(e, c.ErrGrant) {
			t.Fatal(tc.name, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := CheckSeparateRows(ctx, inputs, siblingProofs(0, 4, 4, 2), map[string]int64{"one": pe}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func FuzzSeparateRows(f *testing.F) {
	f.Add(byte(0), byte(4), byte(4), byte(2), byte(1), byte(0))
	f.Add(byte(1), byte(5), byte(4), byte(2), byte(1), byte(0))
	f.Add(byte(0), byte(7), byte(7), byte(9), byte(2), byte(0))
	f.Fuzz(func(t *testing.T, a, b, n, m, w, shift byte) {
		const pe = 65536
		width := int(w%8) + 1
		p := siblingProofs(int64(a), int64(b), int64(n), int64(m))
		base := 16 + int(shift%8)
		p[0].Group.PVs[0].Start = int64(base * pe)
		err := CheckSeparateRows(t.Context(), []string{"two", "one"}, p, map[string]int64{"one": int64(pe * width)})
		// Count occupied extents per row without using byte interval arithmetic.
		var busy [256]bool
		valid := n != 0 && m != 0
		for _, c := range [][2]byte{{a, n}, {b, m}} {
			var used [288]int
			for i := int(c[0]); i < int(c[0])+int(c[1]); i++ {
				if i >= len(busy) || busy[i] {
					valid = false
					break
				}
				busy[i] = true
				used[(i+base)/width]++
			}
			for _, n := range used {
				if n != 0 && n != width {
					valid = false
				}
			}
		}
		if valid != (err == nil) {
			t.Fatal(a, b, n, m, width, base, err)
		}
	})
}
