package xfs

import (
	"context"
	"testing"
)

func FuzzAGReservations(fz *testing.F) {
	fz.Add([]byte{3, 0, 1, 2, 3, 4, 5})
	fz.Add([]byte{0, 255, 255, 255, 0, 1, 10, 77})
	fz.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 || len(data) > 256 {
			return
		}
		per := int64(1) << (data[0] % 7)
		const count = 256
		var want [count]bool
		var a ag
		for i := 1; i+2 < len(data); i += 3 {
			v := int64(data[i])
			if data[i+1]&1 == 0 {
				a.noteTree(v)
				want[v] = true
			} else {
				first := uint32(v%4) * 64
				holes := uint16(data[i+1])<<8 | uint16(data[i+2])
				a.noteChunk(chunk{first: first, holes: holes}, per)
				for n := uint32(0); n < 64; n++ {
					if holes&(1<<(n/4)) == 0 {
						want[int64(first+n)/per] = true
					}
				}
			}
		}
		a.normalize()
		for at := int64(0); at < count; {
			end, x := a.boundary(at, count)
			if end <= at || end > count {
				t.Fatal(at, end)
			}
			for k := at; k < end; k++ {
				if want[k] != x {
					t.Fatal(k, want[k], x)
				}
			}
			at = end
		}
	})
}

func TestAGFLWrap(t *testing.T) {
	x := secondaries()
	b := x[toyStride+1536 : toyStride+2048]
	copy(b, "XAFL")
	be.PutUint32(b[4:], 1)
	b[8] = 0x37
	ids := []int{118, 0, 1}
	for i, k := range ids {
		be.PutUint32(b[36+4*k:], uint32(17+i))
	}
	be.PutUint32(b[44:], 27) // inactive cell
	checksumSector(b, 32)
	v, _ := testGroups(t, x)
	m, _ := v.Single()
	d := disk{geometry: geometry{agblocks: 32, ags: 4, blocks: 128, block: 1024, sector: 512, meta: b[8:24]}, m: m}
	good := ag{flFirst: 118, flLast: 1, flCount: 3}
	for i := 0; i < 6; i++ {
		a := good
		switch i {
		case 1:
			a.flFirst = 119
		case 2:
			a.flCount = 120
		case 3:
			a.flLast = 2
		case 4:
			b[32] ^= 1
		case 5:
			be.PutUint32(b[36:], 33)
			checksumSector(b, 32)
		}
		e := d.freeList(t.Context(), 1, &a)
		if (e == nil) != (i == 0) {
			t.Fatal(i, e)
		}
		if i == 0 {
			a.normalize()
			if len(a.system) != 1 || a.system[0] != (region{17, 20}) {
				t.Fatal(a.system)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if d.freeList(ctx, 1, &good) == nil {
		t.Fatal("cancellation")
	}

}
