package binary_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func mp3Packets() []byte {
	frame := make([]byte, 417)
	copy(frame, []byte{0xff, 0xfb, 0x90, 0xc0})
	return bytes.Repeat(frame, 5)
}

func TestMP3(t *testing.T) {
	data := mp3Packets()
	h := []byte{0xff, 0xfb, 0x90, 0xc0, 0, 0, 0, 0}
	if !bin.MP3Header(h) {
		t.Fatal("standalone first frame")
	}
	h[5] = 128
	if bin.MP3Header(h) {
		t.Fatal("back pointer before start")
	}
	for _, b := range [][]byte{nil, {255, 251, 0, 0}, {255, 251, 252, 192}, {255, 235, 144, 0}, []byte("ID3\x05")} {
		if bin.MP3Header(b) {
			t.Fatal(b)
		}
	}
	q := c.Request{MaxRecord: 1 << 20}
	a := int64(417)
	starts := []int64{0, a, 2 * a, 3 * a, 4 * a}
	v := archiveView(t, data, 1<<23)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := bin.MP3(ctx, v, 0, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := bin.MP3(t.Context(), archiveView(t, data, 6), 0, nil, q); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
	for i := int64(1); i <= int64(len(data)); i++ {
		m, e := bin.MP3(t.Context(), v, 0, nil, c.Request{MaxRecord: i})
		if e != nil || len(m) > 1 || len(m) > 0 && m[0].End > i {
			t.Fatal(i, m, e)
		}
		if i == int64(len(data)) {
			if len(m) != 1 || m[0].Result != "structured" || m[0].End != i {
				t.Fatal(i, m)
			}
		} else if len(m) > 0 && m[0].Bounded() {
			t.Fatal(i, m)
		}
	}
	for first := range starts {
		evaluate, e := bin.PrepareMP3(t.Context(), v, starts, nil, q)
		if e != nil {
			t.Fatal(e)
		}
		for _, off := range starts[first:] {
			m, e := evaluate(t.Context(), off)
			if e != nil || off == 0 && len(m) != 1 || off != 0 && len(m) != 0 {
				t.Fatal(first, off, m, e)
			}
		}
	}
}

func FuzzMP3(f *testing.F) {
	seed := mp3Packets()
	f.Add(seed, uint16(4096))
	f.Add([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), uint16(3500))
	f.Add([]byte("Xing\x00\x00\x00\x03"), uint16(5000))
	f.Fuzz(func(t *testing.T, b []byte, n uint16) {
		if len(b) == 0 || len(b) > 65536 {
			return
		}
		items := [][]byte{b}
		if len(b) < 128 {
			frame := bytes.Clone(seed)
			copy(frame[21:], b)
			tag := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), seed...)
			copy(tag[3:10], b)
			items = append(items, frame, tag)
		}
		for _, raw := range items {
			limit := int64(n) + 1
			m, e := bin.MP3(t.Context(), archiveView(t, raw, 1<<24), 0, nil, c.Request{MaxRecord: limit})
			if e != nil || len(m) > 1 || len(m) == 1 && (m[0].End < 4 || m[0].End > min(int64(len(raw)), limit)) {
				t.Fatal(len(raw), limit, m, e)
			}
		}
	})
}
