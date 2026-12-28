package binary_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func oggPage(flags byte, id, seq uint32, content []byte) []byte {
	h := make([]byte, 28)
	copy(h, "OggS")
	h[5] = flags
	binary.LittleEndian.PutUint32(h[14:], id)
	binary.LittleEndian.PutUint32(h[18:], seq)
	h[26], h[27] = 1, byte(len(content))
	if len(content) == 255 {
		binary.LittleEndian.PutUint64(h[6:], ^uint64(0))
	}
	b := append(h, content...)
	var crc uint32
	for _, v := range b {
		crc ^= uint32(v) << 24
		for i := 0; i < 8; i++ {
			if crc>>31 != 0 {
				crc = (crc << 1) ^ 0x04c11db7
			} else {
				crc <<= 1
			}
		}
	}
	binary.LittleEndian.PutUint32(b[22:], crc)
	return b
}

func TestOggGroup(t *testing.T) {
	first := oggPage(2, 70, 0, bytes.Repeat([]byte{'a'}, 255))
	second := oggPage(6, 71, 0, []byte("embedded stream"))
	last := oggPage(5, 70, 1, []byte("end"))
	combined := bytes.Join([][]byte{first, second, last}, nil)
	raw := append(bytes.Clone(combined), second...)
	at, end := int64(len(first)), int64(len(combined))
	q := c.Request{MaxRecord: end}
	for _, resume := range []bool{false, true} {
		p, e := bin.PrepareOgg(t.Context(), archiveView(t, raw, 1<<21), []int64{0, at, end}, nil, q)
		if e != nil {
			t.Fatal(e)
		}
		if !resume {
			m, e := p(t.Context(), 0)
			if e != nil || len(m) != 1 || m[0].Result != "passed" || m[0].End != end {
				t.Fatal(m, e)
			}
		}
		if m, e := p(t.Context(), at); e != nil || len(m) != 0 {
			t.Fatal(m, e)
		}
		if m, e := p(t.Context(), end); e != nil || len(m) != 1 || m[0].Result != "passed" || m[0].End != int64(len(raw)) {
			t.Fatal(m, e)
		}
	}
	for i := 1; i < len(combined); i++ {
		m, e := bin.Ogg(t.Context(), archiveView(t, raw, 1<<21), 0, nil, c.Request{MaxRecord: int64(i)})
		if e != nil || len(m) > 1 || len(m) > 0 && (m[0].Result == "passed" || m[0].End > int64(i)) {
			t.Fatal(i, m, e)
		}
	}
	for i := range combined {
		b := bytes.Clone(combined)
		b[i] ^= 1
		m, e := bin.Ogg(t.Context(), archiveView(t, b, 1<<21), 0, nil, q)
		if e != nil || len(m) > 1 || len(m) > 0 && m[0].Result == "passed" {
			t.Fatal(i, m, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := bin.Ogg(ctx, archiveView(t, raw, 1<<21), 0, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := bin.Ogg(t.Context(), archiveView(t, raw, 77), 0, nil, q); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
}

func FuzzOgg(f *testing.F) {
	f.Add(oggPage(6, 33, 0, []byte("frame")), uint32(91))
	f.Add(append(oggPage(2, 3, 0, bytes.Repeat([]byte{10}, 255)), oggPage(5, 3, 1, nil)...), uint32(1000))
	f.Fuzz(func(t *testing.T, b []byte, limit uint32) {
		if len(b) == 0 || len(b) > 135000 {
			return
		}
		size := int64(limit) + 1
		m, e := bin.Ogg(t.Context(), archiveView(t, b, 1<<22), 0, nil, c.Request{MaxRecord: size})
		if e != nil || len(m) > 1 || len(m) > 0 && (m[0].End < 27 || m[0].End > min(size, int64(len(b)))) {
			t.Fatal(len(b), size, m, e)
		}
	})
}

func TestOggTrackLimit(t *testing.T) {
	for _, n := range []int{256, 257} {
		var raw []byte
		for i := 0; i < n; i++ {
			raw = append(raw, oggPage(2, uint32(i), 0, []byte("a"))...)
		}
		for i := n - 1; i >= 0; i-- {
			raw = append(raw, oggPage(4, uint32(i), 1, []byte("b"))...)
		}
		m, e := bin.Ogg(t.Context(), archiveView(t, raw, 1<<22), 0, nil, c.Request{MaxRecord: 1 << 20})
		if e != nil || len(m) != 1 {
			t.Fatal(n, m, e)
		}
		if n == 256 && (m[0].Result != "passed" || m[0].End != int64(len(raw))) || n == 257 && (m[0].Result != "prefix" || m[0].End != 256*29) {
			t.Fatal(n, m)
		}
	}
}
