package binary_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func rpmSeed() []byte {
	be := binary.BigEndian
	words := func(a ...uint32) []byte {
		var p []byte
		for _, v := range a {
			p = be.AppendUint32(p, v)
		}
		return p
	}
	type tag struct {
		id, kind uint32
		v        string
	}
	block := func(id uint32, tags ...tag) []byte {
		n := uint32(len(tags) + 1)
		var index, store []byte
		for _, t := range tags {
			if t.kind == 4 {
				for len(store)%4 != 0 {
					store = append(store, 0)
				}
			}
			index = append(index, words(t.id, t.kind, uint32(len(store)), 1)...)
			store = append(store, t.v...)
			if t.kind != 4 {
				store = append(store, 0)
			}
		}
		b := words(0x8eade801, 0, n, uint32(len(store)+16), id, 7, uint32(len(store)), 16)
		b = append(b, index...)
		b = append(b, store...)
		return append(b, words(id, 7, -(16*n), 16)...)
	}
	// A newc trailer with no preceding members.
	p := []byte("070701" + string(bytes.Repeat([]byte("0"), 86)) + "0b00000000TRAILER!!!\x00\x00\x00\x00")
	h := block(63, tag{1000, 6, "example"}, tag{1001, 6, "1.0"}, tag{1002, 6, "1"}, tag{1124, 6, "cpio"},
		tag{5092, 8, fmt.Sprintf("%x", sha256.Sum256(p))})
	s := block(62, tag{273, 6, fmt.Sprintf("%x", sha256.Sum256(h))}, tag{1000, 4, string(words(uint32(len(h) + len(p))))})
	raw := make([]byte, 96)
	copy(raw, bin.RPMMagic+"\x03\x00")
	be.PutUint16(raw[78:], 5)
	raw = append(raw, s...)
	raw = append(raw, make([]byte, -len(raw)&7)...)
	raw = append(raw, h...)
	return append(raw, p...)
}

func TestRPMBounds(t *testing.T) {
	raw := rpmSeed()
	const off = 17
	b := append(make([]byte, off), raw...)
	b = append(b, raw...)
	saved := bytes.Clone(b)
	for n := 1; n <= len(raw)+1; n++ {
		m, e := bin.RPM(t.Context(), archiveView(t, b, 1<<18), off, nil, c.Request{MaxRecord: int64(n)})
		if e != nil || len(m) > 1 {
			t.Fatal(n, m, e)
		}
		if n < 96 {
			if len(m) != 0 {
				t.Fatal(n, m)
			}
			continue
		}
		if len(m) != 1 || m[0].End > int64(off+n) {
			t.Fatal(n, m)
		}
		if n >= len(raw) {
			if m[0].End != int64(off+len(raw)) || m[0].Result != "passed" {
				t.Fatal(n, m)
			}
		} else if m[0].Bounded() {
			t.Fatal(n, m)
		}
	}
	if !bytes.Equal(b, saved) {
		t.Fatal("changed input")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	q := c.Request{MaxRecord: 4096}
	if _, e := bin.RPM(ctx, archiveView(t, b, 1<<16), off, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, n := range []int64{1, 96, 112, 200, 280, 410, int64(len(raw) - 1)} {
		if _, e := bin.RPM(t.Context(), archiveView(t, b, n), off, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(n, e)
		}
	}
}

func FuzzRPM(f *testing.F) {
	seed := rpmSeed()
	f.Add(seed, uint16(0), uint16(4096))
	f.Add([]byte{255, 255, 255, 255}, uint16(104), uint16(4000))
	f.Add([]byte{1, 2}, uint16(120), uint16(512))
	f.Fuzz(func(t *testing.T, b []byte, offset, limit uint16) {
		if len(b) == 0 || len(b) > 65536 {
			return
		}
		other := bytes.Clone(seed)
		copy(other[int(offset)%len(seed):], b)
		for _, raw := range [][]byte{b, other} {
			n := int64(limit) + 1
			m, e := bin.RPM(t.Context(), archiveView(t, raw, 1<<23), 0, nil, c.Request{MaxRecord: n})
			if e != nil || len(m) > 1 || len(m) == 1 && (m[0].End < 96 || m[0].End > min(n, int64(len(raw)))) {
				t.Fatal(n, len(raw), m, e)
			}
		}
	})
}
