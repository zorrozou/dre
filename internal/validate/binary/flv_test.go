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

func flvBlob(kind byte, b []byte) []byte {
	flags := byte(0)
	if kind == 8 {
		flags = 4
	}
	if kind == 9 {
		flags = 1
	}
	h := append([]byte("FLV\x01"), flags, 0, 0, 0, 9, 0, 0, 0, 0)
	n := uint32(len(b))
	h = append(h, kind, byte(n>>16), byte(n>>8), byte(n))
	h = append(h, make([]byte, 7)...)
	h = append(h, b...)
	return binary.BigEndian.AppendUint32(h, 11+n)
}

func TestFLV(t *testing.T) {
	for _, raw := range [][]byte{
		flvBlob(8, []byte{60, 128}),
		flvBlob(9, []byte{0x17, 2, 0, 0, 0}),
		flvBlob(18, []byte("\x02\x00\x03msg\x02\x00\x04test")),
		flvBlob(18, []byte("\x02\x00\x0aonMetaData\x08\x00\x00\x00\x00\x00\x00\x09")),
	} {
		off := int64(7)
		b := append([]byte("padded-"), raw...)
		b = append(b, []byte("next")...)
		q := c.Request{MaxRecord: 1 << 20}
		m, e := bin.FLV(t.Context(), archiveView(t, b, 1<<21), off, nil, q)
		if e != nil || len(m) != 1 || m[0].Result != "structured" || m[0].End != off+int64(len(raw)) {
			t.Fatal(m, e)
		}
		for i := 1; i < len(raw); i++ {
			m, e := bin.FLV(t.Context(), archiveView(t, b, 1<<21), off, nil, c.Request{MaxRecord: int64(i)})
			if e != nil || len(m) > 1 || len(m) > 0 && m[0].Bounded() {
				t.Fatal(i, m, e)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e := bin.FLV(ctx, archiveView(t, b, 1<<21), off, nil, q); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		if _, e := bin.FLV(t.Context(), archiveView(t, b, 11), off, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
	}
}

func FuzzFLV(f *testing.F) {
	f.Add(flvBlob(8, []byte{60, 128}), uint16(500))
	f.Add(flvBlob(18, []byte("\x02\x00\x0aonMetaData\x03\x00\x08filesize\x00"+string(make([]byte, 8))+"\x00\x00\x09")), uint16(65535))
	f.Fuzz(func(t *testing.T, b []byte, n uint16) {
		if len(b) == 0 || len(b) > 65536 {
			return
		}
		limit := int64(n) + 1
		for _, item := range [][]byte{b, flvBlob(18, b), flvBlob(18, bytes.Join([][]byte{[]byte("\x02\x00\x0aonMetaData\x03"), b, []byte("\x00\x00\x09")}, nil))} {
			m, e := bin.FLV(t.Context(), archiveView(t, item, 1<<23), 0, nil, c.Request{MaxRecord: limit})
			if e != nil || len(m) > 1 || len(m) > 0 && (m[0].End < 9 || m[0].End > min(limit, int64(len(item))) || m[0].Result == "passed") {
				t.Fatal(len(item), limit, m, e)
			}
		}
	})
}
