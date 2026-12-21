package md

import (
	"context"
	"encoding/binary"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func transitionSuper(index int, pos uint64, delta int32, shift int32, flags uint32) []byte {
	b := super()
	put := func(p int, v uint32) { binary.LittleEndian.PutUint32(b[p:], v) }
	put(8, flags)
	put(72, 5)
	put(76, 0)
	put(88, 8)
	put(92, 4)
	put(100, 5)
	binary.LittleEndian.PutUint64(b[104:], pos)
	put(112, uint32(delta))
	put(116, 2)
	put(120, 16)
	put(124, uint32(shift))
	put(160, uint32(index))
	put(168, uint32(4+index))
	put(220, 4)
	put(260, 2|3<<16)
	put(216, checksum(b[:264], 216))
	return b
}

func TestShiftAndPositionBounds(t *testing.T) {
	probe := c.MDProbe{Version: "1.2", Offset: 4096}
	w := c.Span{Length: 8 << 20}
	for _, v := range []struct {
		shift, delta int32
		pos          uint64
		flags        uint32
	}{
		{-128, 1, 48, 68}, {math.MaxInt32, 1, 48, 68}, {0, math.MinInt32, 48, 4}, {0, 1, math.MaxUint64, 4}, {0, 1, 48, 4 | 32}, {0, 1, 48, 64},
	} {
		if r, e := v1(transitionSuper(0, v.pos, v.delta, v.shift, v.flags), probe, w); e == nil && len(r.Issues) == 0 {
			t.Fatal(r, v)
		}
	}
}

func TestTransitionReadIsolation(t *testing.T) {
	a := &array{desc: c.ViewDescriptor{ID: "test", Version: "1"}, layout: c.MDArray{Component: 1 << 20, Level: 5, Layout: 2, Chunk: 4096}, slots: make([]slot, 4)}
	for i := range a.slots {
		p := int64(49152)
		if i == 3 {
			p += 512
		}
		a.slots[i].disk = &c.MDRecord{Level: 5, Role: "active", Component: 1 << 20, Count: 4, Chunk: 4096, Layout: 2, Change: &c.MDChange{Level: 5, Layout: 0, Chunk: 8192, Delta: 1, Position: p}}
	}
	size, mapcopy, e := a.prepareTransition()
	if e != nil || size != 2<<20 || len(mapcopy) != 3 {
		t.Fatal(size, mapcopy, e)
	}
	a.desc.Read = c.Span{Length: size}
	mapcopy[1].Mapping = "new"
	w := c.Span{Offset: 49153, Length: 4123}
	n := 0
	e = a.Read(context.Background(), w, func(p content.Piece) error {
		n++
		if p.Span != w || p.State != c.Missing || len(p.Bytes) != 0 || p.Reason != "uncertain MD reshape interval" {
			t.Fatal(p)
		}
		return c.ErrBusy
	})
	if e != c.ErrBusy || n != 1 {
		t.Fatal(e, n)
	}
}

func FuzzTransition(f *testing.F) {
	f.Add(uint64(96), int32(1), int32(-8), uint32(68))
	f.Add(uint64(32), int32(-1), int32(8), uint32(68))
	f.Add(uint64(32), int32(0), int32(8), uint32(100))
	f.Fuzz(func(t *testing.T, pos uint64, delta, shift int32, flags uint32) {
		b := transitionSuper(0, pos, delta, shift, flags|4)
		r, e := v1(b, c.MDProbe{Version: "1.2", Offset: 4096}, c.Span{Length: 8 << 20})
		if e != nil || len(r.Issues) > 0 || r.Role != "active" {
			return
		}
		a := &array{layout: c.MDArray{Level: r.Level, Component: r.Component}, slots: make([]slot, slotCount(r))}
		a.slots[0].disk = r
		n, regions, e := a.prepareTransition()
		if e != nil {
			return
		}
		end := int64(0)
		for _, reg := range regions {
			if reg.Offset != end || !reg.Valid() || reg.End() > n {
				t.Fatal(reg, end, n)
			}
			end = reg.End()
		}
		if end != n || n <= 0 || len(regions) > 3 {
			t.Fatal(end, n, regions)
		}
	})
}
