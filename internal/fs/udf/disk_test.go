package udf

import (
	"bytes"
	"context"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

func reseal(b []byte, at uint32) {
	le.PutUint16(b, 257)
	le.PutUint16(b[2:], 2)
	b[4], b[5] = 0, 0
	le.PutUint16(b[8:], f.CRC16ITU(0, b[16:]))
	le.PutUint16(b[10:], uint16(len(b)-16))
	le.PutUint32(b[12:], at)
	var sum byte
	for _, v := range b[:16] {
		sum += v
	}
	b[4] = sum
}

func TestTagInputs(t *testing.T) {
	b := append(make([]byte, 16), 0x70, 0x6a, 0x77)
	reseal(b, 31)
	if h(b, 8) != 0x3299 {
		t.Fatal("ECMA-167 3/7.2.6")
	}
	if _, e := tag(b, 31, 2); e != nil {
		t.Fatal(e)
	}
	for i := range b {
		b[i] ^= 1
		if _, e := tag(b, 31, 2); e == nil {
			t.Fatal(i)
		}
		b[i] ^= 1
		if _, e := tag(b[:i], 31, 2); e == nil {
			t.Fatal(i)
		}
	}
	for _, at := range []int64{-1, 0, 32, (1 << 32) + 31} {
		if _, e := tag(b, at, 2); e == nil {
			t.Fatal(at)
		}
	}
	if _, e := tag(b, 31, 3); e == nil {
		t.Fatal("tag version")
	}
}

func TestReferenceAndNames(t *testing.T) {
	d := disk{block: 512, part: extent{257, 10}}
	b := make([]byte, 16)
	le.PutUint32(b, 512)
	le.PutUint32(b[4:], 9)
	if id, e := d.reference(b); id != 9 || e != nil {
		t.Fatal(id, e)
	}
	for _, i := range []int{0, 4, 8, 10} {
		b[i] += 2
		if _, e := d.reference(b); e == nil {
			t.Fatal(i)
		}
		b[i] -= 2
	}
	p, e := component([]byte{8, 0xe9})
	if p != "é" || e != nil {
		t.Fatal(p, e)
	}
	q, e := component([]byte{16, 0, 0xe9})
	if p != q || e != nil {
		t.Fatal(q, e)
	}
	for _, raw := range [][]byte{{8, 0}, {16, 0, 0}, {8, '/'}, {16, 0, '/'}, {16, 0xd8, 0}, {8, '.', '.'}, {16, 0, '.'}, {16, 0}, {0, 1}, {}} {
		if _, e := component(raw); e == nil {
			t.Fatal(raw)
		}
	}
}

func FuzzDirectory(fz *testing.F) {
	fz.Add([]byte{8, 'a'}, uint16(0), byte(0), uint8(2))
	fz.Add([]byte{16, 0x68, 0x11}, uint16(4), byte(2), uint8(3))
	fz.Fuzz(func(t *testing.T, name []byte, extra uint16, flags, length uint8) {
		if len(name) > 255 {
			return
		}
		// Reseal arbitrary input to cover checks beyond the outer checksum.
		b := make([]byte, 40+((38+int(extra%64)+len(name)+3)&^3))
		parent, x := b[:40], b[40:]
		for _, fid := range [][]byte{parent, x} {
			le.PutUint16(fid[16:], 1)
			le.PutUint32(fid[20:], 512)
			le.PutUint32(fid[24:], 7)
		}
		parent[18] = 10
		x[18], x[19] = flags, length
		le.PutUint16(x[36:], extra)
		copy(x[38+extra%64:], name)
		reseal(parent, 0)
		reseal(x, 0)
		v, e := f.ReaderView("data", "1", bytes.NewReader(b), int64(len(b)), nil)
		if e != nil {
			t.Fatal(e)
		}
		d := disk{block: 512, part: extent{0, 100}, version: 2, m: f.Member{View: v, ID: "data", Size: int64(len(b))}}
		n := inode{size: int64(len(b)), runs: []f.Run{{Span: f.Span{Length: int64(len(b))}, State: f.Data}}}
		budget := 2
		list, e := d.children(context.Background(), &n, 7, &budget)
		if e != nil {
			return
		}
		if len(list) > 1 || budget != 0 {
			t.Fatal(list, budget)
		}
		for _, x := range list {
			if _, ok := (names.Path{}).Append(x.name, names.OSTACS0); !ok {
				t.Fatal(x)
			}
		}
	})
}

func FuzzAllocations(fz *testing.F) {
	fz.Add([]byte{1, 0, 0, 0, 2, 0, 0, 0}, uint32(1), uint16(1), false)
	fz.Add([]byte{8, 0, 0, 0x80, 0, 0, 0, 0}, uint32(8), uint16(0), false)
	fz.Fuzz(func(t *testing.T, b []byte, size uint32, blocks uint16, long bool) {
		if len(b) > 4096 {
			return
		}
		d := disk{block: 2048, part: extent{257, 1024}}
		n := inode{kind: ordinary, size: int64(size)}
		step := 8
		if long {
			step = 16
		}
		if d.allocations(&n, b, step, uint64(blocks)) != nil {
			return
		}
		var end int64
		for _, r := range n.runs {
			if r.Offset != end || r.Length <= 0 {
				t.Fatal(r)
			}
			end = r.End()
			if r.State == f.Data && (r.Physical < 257*2048 || r.Physical+r.Length > (257+1024)*2048) {
				t.Fatal(r)
			}
		}
		if end != n.size {
			t.Fatal(end, n.size)
		}
	})
}
