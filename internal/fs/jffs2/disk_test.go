package jffs2

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func fixture(t *testing.T, data []byte) f.Volume {
	t.Helper()
	n := int64(len(data))
	v, e := f.ReaderView("data", "test", bytes.NewReader(data), n, nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("reader", "1", []f.Member{{ID: "data", Role: "data", View: v, Size: n, Version: "test"}})
	if e != nil {
		t.Fatal(e)
	}
	return vol
}
func image(order binary.ByteOrder, payload []byte) []byte {
	put := order.PutUint32
	common := func(kind uint16, n int) []byte {
		b := make([]byte, n)
		order.PutUint16(b, 0x1985)
		order.PutUint16(b[2:], kind)
		put(b[4:], uint32(n))
		put(b[8:], checksum(b[:8]))
		return b
	}
	name := common(dirent, 44)
	put(name[12:], 1)
	put(name[20:], 2)
	name[28] = 4
	name[29] = 8
	copy(name[40:], "body")
	put(name[32:], checksum(name[:32]))
	put(name[36:], checksum(name[40:]))
	file := common(inode, 68+len(payload))
	put(file[12:], 2)
	put(file[16:], 1)
	put(file[20:], 0o100644)
	for _, i := range []int{28, 48, 52} {
		put(file[i:], uint32(len(payload)))
	}
	put(file[60:], checksum(payload))
	put(file[64:], checksum(file[:60]))
	copy(file[68:], payload)
	return append(name, file...)
}
func TestReadAndReopen(t *testing.T) {
	for _, o := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		data := image(o, []byte("bytes"))
		v := fixture(t, data)
		d := Driver{}
		p, e := d.Probe(t.Context(), v)
		if e != nil || !p.Matched {
			t.Fatal(e)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e = d.Probe(ctx, v); e != context.Canceled {
			t.Fatal(e)
		}
		wrong := p
		wrong.VolumeID = "other"
		if _, e = d.Open(t.Context(), v, wrong); e != f.ErrCorrupt {
			t.Fatal(e)
		}
		s, e := d.Open(t.Context(), v, p)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.Next(ctx, 0, 1); e != context.Canceled {
			t.Fatal(e)
		}
		if _, e = s.Next(t.Context(), 1, 0); e != f.ErrRange {
			t.Fatal(e)
		}
		if _, e = s.Next(t.Context(), 2, 1); e != f.ErrRange {
			t.Fatal(e)
		}
		b, e := s.Next(t.Context(), 0, 1)
		if e != nil || len(b.Objects) != 1 || b.Next != 1 || !b.Done {
			t.Fatal(b, e)
		}
		s, e = d.Open(t.Context(), v, p)
		if e != nil {
			t.Fatal(e)
		}
		b, e = s.Next(t.Context(), 1, 1)
		if e != nil || b.Next != 1 || !b.Done || len(b.Objects) != 0 {
			t.Fatal(b, e)
		}
	}
}

func FuzzImage(fz *testing.F) {
	fz.Add([]byte("initial"), byte(0))
	fz.Add([]byte{136, 2, 44, 105, 0, 0, 0, 1, 2, 3}, byte(3))
	fz.Fuzz(func(t *testing.T, data []byte, mode byte) {
		if len(data) < 1 || len(data) > 2048 {
			return
		}
		var order binary.ByteOrder = binary.LittleEndian
		if mode&1 != 0 {
			order = binary.BigEndian
		}
		body := image(order, data)
		if mode&2 != 0 {
			for i := 0; i+1 < len(data); i += 2 {
				body[int(data[i])%len(body)] ^= data[i+1]
			}
			if mode&4 != 0 {
				for _, at := range []int{0, 44} {
					order.PutUint32(body[at+8:], checksum(body[at:at+8]))
				}
				order.PutUint32(body[32:], checksum(body[:32]))
				order.PutUint32(body[36:], checksum(body[40:44]))
				order.PutUint32(body[108:], checksum(body[44:104]))
			}
		} else if mode&8 != 0 {
			body = data
		}
		v := fixture(t, body)
		d := Driver{}
		p, e := d.Probe(t.Context(), v)
		if e != nil || !p.Matched {
			return
		}
		s, e := d.Open(t.Context(), v, p)
		if e != nil {
			return
		}
		b, e := s.Next(t.Context(), 0, 128)
		if e != nil {
			t.Fatal(e)
		}
		for _, o := range b.Objects {
			if o.Size != 0 {
				if _, e := v.MapObject("node", o); e != nil && e != f.ErrBudget {
					t.Fatal(e)
				}
			}
		}
		if mode&10 == 0 && (len(b.Objects) != 1 || b.Objects[0].Size != int64(len(data)) || b.Objects[0].Runs[0].Physical != 112) {
			t.Fatal(b)
		}
	})
}
