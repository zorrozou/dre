package binary_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func cpioFixture(kind string, body []byte) []byte {
	m := func(mode int, name string, data []byte) []byte {
		raw := []byte(name + "\x00")
		var h []byte
		align := 4
		switch kind {
		case "bin-le", "bin-be":
			align = 2
			var order binary.AppendByteOrder = binary.LittleEndian
			if kind == "bin-be" {
				order = binary.BigEndian
			}
			for _, v := range []int{070707, 0, 0, mode, 0, 0, 1, 0, 0, 0, len(raw), len(data) >> 16, len(data) & 65535} {
				h = order.AppendUint16(h, uint16(v))
			}
		case "odc":
			align = 1
			h = fmt.Appendf(nil, "070707000000000000%06o00000000000000000100000000000000000%06o%011o", mode, len(raw), len(data))
		default:
			var sum uint32
			if kind == "070702" {
				for _, b := range data {
					sum += uint32(b)
				}
			}
			h = []byte(kind)
			for _, n := range []int{0, mode, 0, 0, 1, 0, len(data), 0, 0, 0, 0, len(raw), int(sum)} {
				h = fmt.Appendf(h, "%08X", n)
			}
		}
		h = append(h, raw...)
		for len(h)%align != 0 {
			h = append(h, 0)
		}
		h = append(h, data...)
		for len(h)%align != 0 {
			h = append(h, 0)
		}
		return h
	}
	return append(m(0100644, "a", body), m(0, "TRAILER!!!", nil)...)
}

var cpioKinds = []string{"bin-le", "bin-be", "odc", "070701", "070702"}

func TestCPIO(t *testing.T) {
	for _, kind := range cpioKinds {
		p := cpioFixture(kind, bytes.Repeat([]byte{0xff}, 65539))
		n := int64(len(p))
		q := c.Request{MaxRecord: n}
		if !bin.CPIOHeader(p[:256]) {
			t.Fatal(kind)
		}
		v := archiveView(t, p, 1<<20)
		m, e := bin.CPIO(t.Context(), v, 0, nil, q)
		if e != nil || len(m) != 1 || m[0].End != n || m[0].Result != "structured" {
			t.Fatal(kind, m, e)
		}
		q.MaxRecord--
		m, e = bin.CPIO(t.Context(), v, 0, nil, q)
		if e != nil || len(m) != 1 || m[0].Bounded() || m[0].Grade(m[0].End, m[0].End, false) != "partial" {
			t.Fatal(kind, m, e)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e := bin.CPIO(ctx, v, 0, nil, q); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		if _, e := bin.CPIO(t.Context(), archiveView(t, p, 32), 0, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
	}
	// Validation must propagate exhaustion inside a checksummed payload.
	p := cpioFixture("070702", bytes.Repeat([]byte{255}, 17000000))
	q := c.Request{MaxRecord: int64(len(p))}
	if _, e := bin.CPIO(t.Context(), archiveView(t, p, 1024), 0, nil, q); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
	m, e := bin.CPIO(t.Context(), archiveView(t, p, q.MaxRecord+512), 0, nil, q)
	if e != nil || len(m) != 1 || !m[0].Bounded() {
		t.Fatal("32-bit wrap", e, m)
	}
}

func FuzzCPIO(f *testing.F) {
	for _, kind := range cpioKinds {
		f.Add(cpioFixture(kind, []byte("abc")), uint16(8192))
	}
	f.Fuzz(func(t *testing.T, p []byte, limit uint16) {
		if len(p) == 0 || len(p) > 16384 {
			return
		}
		v := archiveView(t, p, 2<<20)
		q := c.Request{MaxRecord: max(1, int64(limit))}
		m, e := bin.CPIO(t.Context(), v, 0, nil, q)
		if e != nil || len(m) > 1 {
			t.Fatal(e, m)
		}
		probe := bin.CPIOHeader(p[:min(len(p), 256)])
		if len(m) == 0 {
			return
		}
		w, e := m[0].Region(v.Descriptor().Read, 0, q.MaxRecord)
		if e != nil {
			t.Fatal(m, e)
		}
		if m[0].Bounded() {
			if !probe || w.Length < 64 || !bytes.Contains(p[:w.Length], []byte("TRAILER!!!\x00")) {
				t.Fatal(m)
			}
			q.MaxRecord = w.Length - 1
			m, e = bin.CPIO(t.Context(), v, 0, nil, q)
			if e != nil || len(m) > 0 && m[0].Bounded() {
				t.Fatal(m, e)
			}
		}
	})
}
