package binary_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func TestTranslogHintLimits(t *testing.T) {
	raw := bytes.Repeat([]byte{35}, 3*512)
	copy(raw, bin.TranslogHintMagic)
	clear(raw[512:1024])
	v := archiveView(t, raw, 1<<21)
	for _, size := range []int64{0, 23, 256, 513, 70000} {
		_, err := bin.TranslogHint(t.Context(), v, 0, nil, c.Request{HintBlockSize: size, MaxRecord: 4096})
		if !errors.Is(err, c.ErrRange) {
			t.Fatal(size, err)
		}
	}
	for _, n := range []int64{4, 511, 512, 513, 1024, 1536, 16384} {
		q := c.Request{HintBlockSize: 512, MaxRecord: n}
		rows, e := bin.TranslogHint(t.Context(), v, 0, nil, q)
		if e != nil || len(rows) != 1 || rows[0].Bounded() {
			t.Fatal(n, rows, e)
		}
		if n < 512 {
			if rows[0].End != 4 || rows[0].Result != "unbounded" {
				t.Fatal(rows)
			}
		} else if rows[0].End != 512 || rows[0].Result != "prefix" {
			t.Fatal(rows)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := bin.TranslogHint(ctx, v, 0, nil, c.Request{HintBlockSize: 512, MaxRecord: 4096}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func FuzzTranslogHint(f *testing.F) {
	f.Add([]byte{0, 0, 2, 4}, uint16(1), byte(0))
	f.Add(bytes.Repeat([]byte("demo"), 259), uint16(8100), byte(0))
	f.Add(make([]byte, 8192), uint16(9990), byte(1))
	f.Fuzz(func(t *testing.T, data []byte, limit uint16, power byte) {
		if len(data) > 65536 {
			return
		}
		raw := append([]byte(bin.TranslogHintMagic), data...)
		width := 512 << (power % 8)
		n := min(len(raw), int(limit)+1)
		want := 0
		for want+width <= n && len(bytes.TrimRight(raw[want:want+width], "\x00")) != 0 {
			want += width
		}
		q := c.Request{HintBlockSize: int64(width), MaxRecord: int64(n)}
		r, e := bin.TranslogHint(t.Context(), archiveView(t, raw, 1<<21), 0, nil, q)
		if e != nil || len(r) > 1 || len(r) == 1 && (r[0].End > int64(n) || r[0].Bounded()) {
			t.Fatal(r, e)
		}
		if want > 0 && (len(r) != 1 || r[0].Result != "prefix" || r[0].End != int64(want)) ||
			want == 0 && len(r) > 0 && r[0].Result == "prefix" {
			t.Fatal(n, width, want, r)
		}
	})
}
