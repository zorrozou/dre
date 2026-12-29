package ext4

import "testing"

func TestPartialReservation(t *testing.T) {
	original := editLayout{n: 3, blocks: 8, runs: [4]editRun{{0, 500, 1}, {1, 501, 6}, {7, 507, 1}}, reserved: [4]bool{false, true}}
	left := editLayout{n: 3, blocks: 8, runs: [4]editRun{{0, 500, 3}, {3, 503, 4}, {7, 507, 1}}, reserved: [4]bool{false, true}}
	right := editLayout{n: 3, blocks: 8, runs: [4]editRun{{0, 500, 1}, {1, 501, 4}, {5, 505, 3}}, reserved: [4]bool{false, true}}
	for i, after := range []editLayout{left, right} {
		run, ok := original.conversion(after)
		if !ok || run != (editRun{int64(1 + 4*i), int64(501 + 4*i), 2}) {
			t.Fatal(i, run, ok)
		}
	}
	// A reservation split in the middle keeps its own two edge runs.
	before := original
	before.n, before.blocks = 2, 7
	middle := editLayout{n: 4, blocks: 7, runs: [4]editRun{{0, 500, 1}, {1, 501, 2}, {3, 503, 1}, {4, 504, 3}}, reserved: [4]bool{false, true, false, true}}
	if run, ok := before.conversion(middle); !ok || run != (editRun{3, 503, 1}) {
		t.Fatal(run, ok)
	}
	for i, mutate := range []func(*editLayout){
		func(m *editLayout) { m.runs[1].start++ },
		func(m *editLayout) { m.runs[3].start++ },
		func(m *editLayout) { m.runs[2].start += 200 },
		func(m *editLayout) { m.runs[1].logical++ },
		func(m *editLayout) { m.runs[3].logical-- },
		func(m *editLayout) { m.runs[2].logical++ },
		func(m *editLayout) { m.runs[2].count = 2 },
		func(m *editLayout) { m.runs[3].count-- },
		func(m *editLayout) { m.runs[1].count = 6 },
		func(m *editLayout) { m.runs[1].count++ },
		func(m *editLayout) { m.reserved[2] = true },
		func(m *editLayout) { m.reserved[1] = false },
		func(m *editLayout) { m.reserved[3] = false },
		func(m *editLayout) { m.reserved[0] = true },
		func(m *editLayout) { m.blocks = 6 },
		func(m *editLayout) { m.n = 5 },
	} {
		after := middle
		mutate(&after)
		if _, ok := before.conversion(after); ok {
			t.Fatal(i, after)
		}
	}
	// Equal covered blocks but two separated conversions are unsupported.
	two := editLayout{n: 4, blocks: 7, runs: [4]editRun{{0, 500, 1}, {1, 501, 2}, {3, 503, 2}, {5, 505, 2}}, reserved: [4]bool{false, false, true}}
	if _, ok := before.conversion(two); ok {
		t.Fatal(two)
	}
}

// Partition a previously unwritten run into up to three new intervals.
// Independently compare every covered block and require one initialized
// interval. A row split without any state change is unsupported.
func FuzzPartialReservation(f *testing.F) {
	f.Add(uint8(23), uint8(3), uint8(9), uint8(5), uint8(0), uint8(0))
	f.Add(uint8(7), uint8(1), uint8(0), uint8(2), uint8(2), uint8(1))
	f.Add(uint8(5), uint8(1), uint8(3), uint8(5), uint8(4), uint8(0))
	f.Fuzz(func(t *testing.T, n, a, b, flags, move, dist uint8) {
		count := int64(3 + n%210)
		start := int64(7 + dist%4)
		addr := int64(10_000)
		orig := editLayout{n: 2, blocks: count + 2, runs: [4]editRun{{2, 200, 2}, {start, addr, count}}, reserved: [4]bool{false, true}}
		final := editLayout{n: 1, blocks: count + 2}
		final.runs[0] = orig.runs[0]
		first, last := int64(a)%(count+1), int64(b)%(count+1)
		if first > last {
			first, last = last, first
		}
		pos := int64(0)
		for _, end := range []int64{first, last, count} {
			if end == pos {
				continue
			}
			i := final.n
			final.runs[i] = editRun{start + pos, addr + pos + int64((move>>(i-1))&1), end - pos}
			final.reserved[i] = flags&(1<<(i-1)) != 0
			final.n++
			pos = end
		}
		good := true
		var written int64
		var want editRun
		for i := 1; i < final.n; i++ {
			r := final.runs[i]
			if i > 1 && final.reserved[i] == final.reserved[i-1] {
				good = false
			}
			for j := int64(0); j < r.count; j++ {
				if r.start+j != addr+(r.logical+j-start) {
					good = false
				}
				if !final.reserved[i] {
					if written == 0 {
						want = editRun{r.logical, r.start, 0}
					}
					if want.logical+written != r.logical+j {
						good = false
					}
					written++
				}
			}
		}
		good = good && written > 0
		want.count = written
		got, ok := orig.conversion(final)
		if ok != good || ok && got != want {
			t.Fatalf("before %+v after %+v got %v/%t want %v/%t", orig, final, got, ok, want, good)
		}
	})
}
