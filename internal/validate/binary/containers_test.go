package binary_test

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func indexOnly7(header []byte) []byte {
	b := append([]byte(bin.SevenMagic), 0, 4)
	b = append(b, make([]byte, 24)...)
	binary.LittleEndian.PutUint64(b[20:], uint64(len(header)))
	binary.LittleEndian.PutUint32(b[28:], crc32.ChecksumIEEE(header))
	binary.LittleEndian.PutUint32(b[8:], crc32.ChecksumIEEE(b[12:]))
	return append(b, header...)
}

func r5Fields(b []byte) []byte {
	rec := binary.AppendUvarint(nil, uint64(len(b)))
	rec = append(rec, b...)
	return append(binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(rec)), rec...)
}
func r5Bookends(middle []byte) []byte {
	b := append([]byte(bin.RAR5Marker), 0)
	b = append(b, r5Fields([]byte{1, 0, 0})...)
	if len(middle) != 0 {
		b = append(b, r5Fields(middle)...)
	}
	return append(b, r5Fields([]byte{5, 4, 0})...)
}

func TestContainerScope(t *testing.T) {
	h := make([]byte, 131079)
	h[0] = 1
	for i, item := range []struct {
		check driver.Checker
		data  []byte
	}{{bin.SevenZip, indexOnly7(nil)}, {bin.SevenZip, indexOnly7(h)}, {bin.RAR, r5Bookends(nil)}} {
		size := int64(len(item.data))
		q := c.Request{MaxRecord: size}
		b := append([]byte("shift"), item.data...)
		view := archiveView(t, b, 1<<21)
		m, e := item.check(t.Context(), view, 5, nil, q)
		if e != nil || len(m) != 1 || m[0].End != 5+size || m[0].Result != "structured" {
			t.Fatal(i, e, m)
		}
		stop, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e = item.check(stop, view, 5, nil, q); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		if _, e = item.check(t.Context(), archiveView(t, b, 2), 5, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		q.MaxRecord--
		m, e = item.check(t.Context(), view, 5, nil, q)
		if e != nil || len(m) > 0 && m[0].Bounded() {
			t.Fatal(i, e, m)
		}
	}
}

func FuzzArchiveEnvelope(f *testing.F) {
	for _, b := range [][]byte{{1, 0}, {2, 2, 0, 0, 0, 0, 0, 1, 1, 'x'}, {3, 3, 1, 2}, {5, 4, 0}, {2, 0x80, 0x80}} {
		f.Add(b, uint16(3500))
	}
	f.Fuzz(func(t *testing.T, b []byte, max uint16) {
		if len(b) > 32768 {
			return
		}
		for i, p := range [][]byte{indexOnly7(b), r5Bookends(b), append([]byte(bin.RAR4Magic), b...)} {
			var check driver.Checker = bin.RAR
			if i == 0 {
				check = bin.SevenZip
			}
			limit := 1 + int64(max)
			m, e := check(t.Context(), archiveView(t, p, 1<<21), 0, nil, c.Request{MaxRecord: limit})
			if e != nil || len(m) > 1 || len(m) > 0 && (m[0].End < 1 || m[0].End > min(limit, int64(len(p))) || m[0].Result == "passed") {
				t.Fatal(i, limit, len(p), e, m)
			}
		}
	})
}
