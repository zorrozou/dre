package lvm2

import (
	"bytes"
	"context"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func FuzzExceptionBounds(f *testing.F) {
	f.Add(uint64(0), uint64(2), uint64(1), uint64(3))
	f.Add(uint64(1), uint64(5), uint64(1), uint64(5))
	f.Add(uint64(1), uint64(0), uint64(0), uint64(0))
	f.Fuzz(func(t *testing.T, a, b, x, y uint64) {
		const u = 4096
		data := make([]byte, 7*u)
		for i, n := range []uint32{0x70416e53, 1, 1, 8} {
			le.PutUint32(data[4*i:], n)
		}
		for i, n := range []uint64{a, b, x, y} {
			le.PutUint64(data[u+8*i:], n)
		}
		v, _ := content.NewSource(bytes.NewReader(data), "store", c.ViewDescriptor{ID: "store", Read: c.Span{Length: 7 * u}}, nil, u, 0)
		info := c.LVMSnapshot{Chunk: u}
		out, e := exceptions(context.Background(), v, 3*u, &info)
		if e != nil {
			return
		}
		if info.Tables != 1 || info.Exceptions != len(out) {
			t.Fatal(info)
		}
		for i, p := range out {
			if i < 0 || i >= 3 || p.chunk < 2 || p.chunk >= 7 || p.record < u || p.record >= 2*u {
				t.Fatal(i, p)
			}
		}
		if b != 0 && y != 0 && (x == a || b == y) {
			t.Fatal("duplicate accepted")
		}
	})
}
