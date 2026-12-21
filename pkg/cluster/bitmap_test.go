package cluster

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestBitmapLimits(t *testing.T) {
	m := Bitmap{WordBytes: 2, BigEndian: true, Order: MSB0}
	b := []byte{0xc0, 0, 0, 1}
	n := 0
	accept := func(first, count int64, set bool) error { n++; return nil }
	for _, v := range []Bitmap{{2, true, 0}, {-1, true, LSB0}, {3, false, MSB0}, {0, true, LSB0}} {
		if err := v.Walk(context.Background(), b, 1, 4, accept); !errors.Is(err, f.ErrRange) {
			t.Fatal(err)
		}
	}
	for _, bits := range []int64{-1, 0, 33, 1 << 62} {
		if err := m.Walk(context.Background(), b, bits, 4, accept); !errors.Is(err, f.ErrRange) {
			t.Fatal(err)
		}
	}
	if err := m.Walk(context.Background(), b[:3], 17, 4, accept); !errors.Is(err, f.ErrRange) || n != 0 {
		t.Fatal(n, err)
	}
	if err := m.Walk(context.Background(), b, 32, 2, accept); !errors.Is(err, f.ErrBudget) || n != 2 {
		t.Fatal(n, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	if err := m.Walk(ctx, b, 32, 3, func(i, l int64, v bool) error { stop(); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := m.Walk(ctx, b, 32, 3, accept); !errors.Is(err, context.Canceled) || n != 2 {
		t.Fatal(n, err)
	}
	if err := m.Walk(context.Background(), b, 32, 3, func(i, l int64, v bool) error { return f.ErrGap }); !errors.Is(err, f.ErrGap) {
		t.Fatal(err)
	}
}

func FuzzBitmap(fz *testing.F) {
	fz.Add([]byte{1, 2, 4, 8, 16, 32, 64, 128}, byte(15), uint16(63))
	fz.Add([]byte{0xff, 0xff, 0xff, 0xff, 0, 0, 1, 0}, byte(2), uint16(47))
	fz.Add([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, byte(3), uint16(127))
	fz.Fuzz(func(t *testing.T, b []byte, flags byte, limit uint16) {
		w := 1 << (flags & 3)
		if len(b) < w || len(b) > 4096 {
			return
		}
		m := Bitmap{WordBytes: w, BigEndian: flags&4 != 0, Order: LSB0}
		if flags&8 != 0 {
			m.Order = MSB0
		}
		n := 1 + int(limit)%(len(b)/w*w*8)
		var prior bool
		var pos int
		err := m.Walk(context.Background(), b, int64(n), n, func(first, l int64, set bool) error {
			if first != int64(pos) || l <= 0 || int(first+l) > n || first > 0 && prior == set {
				t.Fatal("range", first, l, set)
			}
			prior = set
			for end := pos + int(l); pos < end; pos++ {
				word, bit := pos/(8*w), pos%(8*w)
				if m.Order == MSB0 {
					bit = 8*w - 1 - bit
				}
				k := bit / 8
				if m.BigEndian {
					k = w - 1 - k
				}
				if (b[word*w+k]>>(bit%8)&1 == 1) != set {
					t.Fatal(m, pos, b)
				}
			}
			return nil
		})
		if err != nil || pos != n {
			t.Fatal(pos, n, err)
		}
	})
}
