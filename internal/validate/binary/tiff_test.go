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

type tiffOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

func smallTIFF(order tiffOrder, large bool) []byte {
	p := []byte("II")
	if order == binary.BigEndian {
		p = []byte("MM")
	}
	u16 := func(n int) { p = order.AppendUint16(p, uint16(n)) }
	offset := func(n int) {
		if large {
			p = order.AppendUint64(p, uint64(n))
		} else {
			p = order.AppendUint32(p, uint32(n))
		}
	}
	if large {
		u16(43)
		u16(8)
		u16(0)
		offset(16)
		offset(5)
	} else {
		u16(42)
		offset(8)
		u16(5)
	}
	pos := 74
	if large {
		pos = 132
	}
	for _, pair := range [][2]int{{256, 8}, {257, 3}, {262, 1}, {273, pos}, {279, 3}} {
		u16(pair[0])
		u16(4)
		offset(1)
		p = order.AppendUint32(p, uint32(pair[1]))
		if large {
			p = append(p, 0, 0, 0, 0)
		}
	}
	offset(0)
	return append(p, 0xaa, 0, 0x55)
}

func TestTIFFOffsets(t *testing.T) {
	for _, o := range []tiffOrder{binary.BigEndian, binary.LittleEndian} {
		for _, large := range []bool{false, true} {
			raw := smallTIFF(o, large)
			b := append([]byte("prefix"), raw...)
			b = append(b, "next"...)
			v := archiveView(t, b, 1<<21)
			q := c.Request{MaxRecord: 1 << 16}
			m, e := bin.TIFF(t.Context(), v, 6, nil, q)
			if e != nil || len(m) != 1 || m[0].End != int64(6+len(raw)) || m[0].Result != "structured" {
				t.Fatal(large, m, e)
			}
			stop, cancel := context.WithCancel(t.Context())
			cancel()
			if _, e = bin.TIFF(stop, v, 6, nil, q); !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if _, e = bin.TIFF(t.Context(), archiveView(t, raw, 8), 0, nil, q); !errors.Is(e, c.ErrBudget) {
				t.Fatal(e)
			}
			for i := 1; i < len(raw); i++ {
				q.MaxRecord = int64(i)
				m, e = bin.TIFF(t.Context(), v, 6, nil, q)
				if e != nil || len(m) > 0 && m[0].Bounded() {
					t.Fatal(large, i, m, e)
				}
			}
			if !large {
				continue
			}
			for _, at := range []int{8, 16, 28, 88, 108, 124} {
				d := bytes.Clone(raw)
				o.PutUint64(d[at:], ^uint64(0))
				m, e = bin.TIFF(t.Context(), archiveView(t, d, 1<<21), 0, nil, c.Request{MaxRecord: 1 << 20})
				if e != nil || len(m) > 0 && m[0].Bounded() {
					t.Fatal(at, m, e)
				}
			}
		}
	}
}

func FuzzTIFF(f *testing.F) {
	for _, o := range []tiffOrder{binary.BigEndian, binary.LittleEndian} {
		for _, large := range []bool{false, true} {
			f.Add(smallTIFF(o, large), uint16(65000))
		}
	}
	f.Fuzz(func(t *testing.T, data []byte, size uint16) {
		if len(data) == 0 || len(data) > 65536 {
			return
		}
		limit := int64(size) + 1
		m, e := bin.TIFF(t.Context(), archiveView(t, data, 1<<24), 0, nil, c.Request{MaxRecord: limit})
		if e != nil || len(m) > 1 || len(m) > 0 && (m[0].End < 8 || m[0].End > min(limit, int64(len(data))) || m[0].Result == "passed") {
			t.Fatal(len(data), m, e, limit)
		}
	})
}
