package md

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func super() []byte {
	b := make([]byte, 4096)
	put := func(p int, n uint32) { binary.LittleEndian.PutUint32(b[p:], n) }
	put(0, magic)
	put(4, 1)
	put(16, 7)
	put(64, 444)
	put(72, 1)
	put(80, 1024)
	put(92, 2)
	put(128, 128)
	put(136, 4096)
	put(144, 8)
	put(168, 4)
	put(200, 31)
	binary.LittleEndian.PutUint64(b[208:], math.MaxUint64)
	put(220, 2)
	put(256, 1<<16)
	put(216, checksum(b[:260], 216))
	return b
}
func TestInvalidGeometryEvenWithChecksum(t *testing.T) {
	probe := c.MDProbe{Version: "1.2", Offset: 4096}
	w := c.Span{Length: 8 << 20}
	if r, e := v1(super(), probe, w); e != nil || r.Number != 0 || r.Slot != 0 || !r.Clean {
		t.Fatal(r, e)
	}
	for _, pair := range [][2]uint32{{4, 2}, {16, 0}, {64, 0}, {80, 0}, {80, 9000}, {92, 0}, {92, 257}, {128, 0}, {132, math.MaxUint32}, {136, 20000}, {144, 7}, {160, 2}, {220, 0}, {220, 1921}, {256, 2}} {
		b := super()
		binary.LittleEndian.PutUint32(b[pair[0]:], pair[1])
		binary.LittleEndian.PutUint32(b[216:], checksum(b[:260], 216))
		if r, e := v1(b, probe, w); e == nil {
			t.Fatal(pair, r)
		}
	}
	if _, e := v1(super()[:257], probe, w); e == nil {
		t.Fatal("truncated role table")
	}
}
func TestReservedAndOverlappingMetadata(t *testing.T) {
	probe := c.MDProbe{Version: "1.1", Offset: 0}
	w := c.Span{Length: 8 << 20}
	for _, mutate := range []func([]byte){
		func(b []byte) { b[12] = 1 }, func(b []byte) { b[255] = 1 }, func(b []byte) { b[224] = 1 },
	} {
		b := super()
		binary.LittleEndian.PutUint64(b[144:], 0)
		mutate(b)
		binary.LittleEndian.PutUint32(b[216:], checksum(b[:260], 216))
		if r, e := v1(b, probe, w); e != nil || len(r.Issues) == 0 {
			t.Fatal(r, e)
		}
	}
	for _, mutate := range []func([]byte){
		func(b []byte) { binary.LittleEndian.PutUint64(b[128:], 0) },
		func(b []byte) { binary.LittleEndian.PutUint64(b[136:], 9); binary.LittleEndian.PutUint64(b[80:], 9) },
		func(b []byte) { binary.LittleEndian.PutUint16(b[258:], 0xff4a) },
	} {
		b := super()
		binary.LittleEndian.PutUint64(b[144:], 0)
		mutate(b)
		binary.LittleEndian.PutUint32(b[216:], checksum(b[:260], 216))
		if _, err := v1(b, probe, w); err == nil {
			t.Fatal("invalid extent or role accepted")
		}
	}
}

func TestShortReadsAndCancelled(t *testing.T) {
	b := make([]byte, 8<<20)
	copy(b[4096:], super())
	input := func(gaps []c.Span, limit int64) Input {
		v, e := content.NewSource(bytes.NewReader(b), "a", c.ViewDescriptor{ID: "a", Read: c.Span{Length: int64(len(b))}}, gaps, 127, limit)
		if e != nil {
			t.Fatal(e)
		}
		return Input{"a", v}
	}
	ctx := context.Background()
	d := input(nil, 16384)
	inv, e := Inspect(ctx, []Input{d})
	if e != nil || len(inv.Arrays) != 1 || inv.Arrays[0].Members[0] != "a" || inv.Arrays[0].Members[1] != "" || inv.Status != "partial" {
		t.Fatal(inv, e)
	}
	g := input([]c.Span{{Offset: 4097, Length: 1}}, 0)
	inv, e = Inspect(ctx, []Input{g})
	if e != nil || len(inv.Arrays) != 0 || inv.Inputs[0].Status != "unavailable" {
		t.Fatal(inv, e)
	}
	if _, e = Inspect(ctx, []Input{input(nil, 16383)}); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = Inspect(canceled, []Input{g}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func FuzzSuperblockBounds(f *testing.F) {
	f.Add(super(), uint32(128), uint64(8), false)
	f.Add([]byte{0, 1}, uint32(220), uint64(1920), true)
	f.Fuzz(func(t *testing.T, raw []byte, at uint32, value uint64, old bool) {
		b := make([]byte, 4096)
		copy(b, raw)
		binary.LittleEndian.PutUint64(b[at%4089:], value)
		w := c.Span{Length: 8 << 20}
		if old {
			binary.LittleEndian.PutUint32(b[152:], checksum(b, 152))
			legacy(b, c.MDProbe{Version: "0.90", Offset: w.End() - 65536}, w)
		} else {
			if n := u32(b, 220); n <= 1920 {
				binary.LittleEndian.PutUint32(b[216:], checksum(b[:256+2*int(n)], 216))
			}
			v1(b, c.MDProbe{Version: "1.2", Offset: 4096}, w)
		}
	})
}
