package binary_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func tinyTranslog() []byte {
	head := append([]byte(bin.TranslogMagic), 0, 0, 0, 3, 0, 0, 0, 3, 'a', 'b', 'c')
	be := binary.BigEndian
	head = be.AppendUint64(head, 3)
	head = be.AppendUint32(head, crc32.ChecksumIEEE(head))
	for i := range 2 {
		op := be.AppendUint64([]byte{4}, uint64(i))
		op = be.AppendUint64(op, 2)
		op = append(op, 1, 'x')
		head = be.AppendUint32(head, uint32(len(op)+4))
		head = append(head, op...)
		head = be.AppendUint32(head, crc32.ChecksumIEEE(op))
	}
	return head
}

func TestTranslogPrefixes(t *testing.T) {
	log := tinyTranslog()
	first, last := 63, 90
	if len(log) != last {
		t.Fatal(len(log))
	}
	data := append([]byte("offset"), log...)
	data = append(data, log...)
	origin := bytes.Clone(data)
	for n := 1; n <= len(data)-6; n++ {
		m, err := bin.Translog(t.Context(), archiveView(t, data, 1<<20), 6, nil, c.Request{MaxRecord: int64(n)})
		if err != nil || len(m) > 1 {
			t.Fatal(n, m, err)
		}
		if n < first {
			if len(m) > 0 && (m[0].End > 6+int64(n) || m[0].Bounded() || m[0].Result == "prefix") {
				t.Fatal(n, m)
			}
			continue
		}
		end := first
		if n >= last {
			end = last
		}
		if len(m) != 1 || m[0].End != int64(6+end) || m[0].Result != "prefix" || m[0].Bounded() {
			t.Fatal(n, m)
		}
	}
	if !bytes.Equal(data, origin) {
		t.Fatal("input mutated")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := bin.Translog(ctx, archiveView(t, data, 1<<20), 6, nil, c.Request{MaxRecord: 90}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := bin.Translog(t.Context(), archiveView(t, log, 50), 0, nil, c.Request{MaxRecord: 90}); !errors.Is(err, c.ErrBudget) {
		t.Fatal(err)
	}
}

func FuzzTranslog(f *testing.F) {
	base := tinyTranslog()
	f.Add(base, uint16(0), uint16(123))
	f.Add([]byte{2, 11, 3, 't', 'w', 'o'}, uint16(40), uint16(90))
	f.Add([]byte{0xff, 0xff, 0xff, 0xff}, uint16(36), uint16(128))
	f.Fuzz(func(t *testing.T, raw []byte, pos, limit uint16) {
		if len(raw) < 1 || len(raw) > 65536 {
			return
		}
		edited := bytes.Clone(base)
		copy(edited[int(pos)%len(edited):], raw)
		checked := bytes.Clone(edited)
		// Keep checksums valid in one branch to reach the field parser.
		for _, p := range [][2]int{{0, 32}, {40, 59}, {67, 86}} {
			binary.BigEndian.PutUint32(checked[p[1]:], crc32.ChecksumIEEE(checked[p[0]:p[1]]))
		}
		for _, sample := range [][]byte{raw, edited, checked} {
			n := int64(limit) + 1
			m, err := bin.Translog(t.Context(), archiveView(t, sample, 1<<20), 0, nil, c.Request{MaxRecord: n})
			if err != nil || len(m) > 1 || len(m) > 0 && (m[0].Bounded() || m[0].End < 21 || m[0].End > min(n, int64(len(sample)))) {
				t.Fatal(n, len(sample), m, err)
			}
		}
	})
}
