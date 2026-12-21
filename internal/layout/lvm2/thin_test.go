package lvm2

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func TestThinRandomAccess(t *testing.T) {
	const unit = 192 << 10
	const length = 5*unit + 159
	random := rand.New(rand.NewPCG(41, 12))
	data := make([]byte, 4*unit)
	ext := make([]byte, 3*unit+599)
	for j := range data {
		data[j] = byte(random.Uint32())
	}
	for j := range ext {
		ext[j] = byte(random.Uint32())
	}
	source := func(name string, raw []byte) content.View {
		v, e := content.NewSource(bytes.NewReader(raw), name, c.ViewDescriptor{ID: name, Read: c.Span{Length: int64(len(raw))}}, nil, 1023, 0)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	v := thinView{
		d:         c.ViewDescriptor{ID: "pick", Read: c.Span{Length: length}},
		runs:      []thinRun{{1, 3, 2, 64}, {4, 5, thinUnknown, 4096}, {5, 6, 0, 5552}},
		info:      c.LVMThin{Chunk: unit, External: "ext", Data: "data", Metadata: "meta", Root: 765},
		allocated: map[uint64]thinAllocation{0: {page: 10, bits: []byte{0xda}}},
		data:      source("data", data), external: source("ext", ext),
	}
	truth := make([]byte, length)
	copy(truth, ext)
	copy(truth[unit:], data[2*unit:])
	copy(truth[5*unit:], data)
	ctx := context.Background()
	for j := 0; j < 1000; j++ {
		start := random.Int64N(length)
		w := c.Span{Offset: start, Length: 1 + random.Int64N(min(length-start, unit*2))}
		pos := w.Offset
		e := v.Read(ctx, w, func(p content.Piece) error {
			if p.Offset != pos || !w.Contains(p.Span) || p.Mapping == nil || p.Mapping.Logical != pos {
				t.Fatal(w, p.Extent)
			}
			if p.Offset >= 4*unit && p.Offset < 5*unit {
				if p.End() > 5*unit || p.State != c.Missing || len(p.Bytes) != 0 || p.Mapping.Kind != "thin-unknown" {
					t.Fatal(p.Extent)
				}
			} else if !bytes.Equal(p.Bytes, truth[pos:p.End()]) {
				t.Fatal(p.Extent)
			}
			if p.Mapping.Kind == "thin-data" {
				want := int64(5552)
				if p.Offset < 3*unit {
					want = 64 + 8*(p.Offset/unit-1)
				}
				if p.Mapping.Record != want || p.Physical != p.Mapping.Address {
					t.Fatal(p.Extent)
				}
			}
			if p.State == c.Zero && (pos < int64(len(ext)) || p.End() > 4*unit) {
				t.Fatal("false zero", p.Extent)
			}
			pos = p.End()
			return nil
		})
		if e != nil || pos != w.End() {
			t.Fatal(w, e, pos)
		}
	}
	stop := func(content.Piece) error { return c.ErrBusy }
	for j := int64(0); j < 6; j++ {
		if err := v.Read(ctx, c.Span{Offset: j * unit, Length: 1}, stop); !errors.Is(err, c.ErrBusy) {
			t.Fatal(j, err)
		}
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := v.Read(cancelCtx, c.Span{Length: 1}, stop); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := v.Read(ctx, c.Span{Offset: length, Length: 1}, stop); !errors.Is(err, c.ErrRange) {
		t.Fatal(err)
	}
}

func FuzzThinPage(f *testing.F) {
	f.Add(uint32(2), uint32(252), uint32(252), uint32(8), uint64(2))
	f.Add(uint32(1), uint32(2), uint32(252), uint32(8), uint64(20))
	f.Add(uint32(2), uint32(0), uint32(126), uint32(24), uint64(0))
	f.Fuzz(func(t *testing.T, kind, n, limit, width uint32, ref uint64) {
		raw := make([]byte, thinPage)
		for off := 32; off < thinPage; off += 8 {
			le.PutUint64(raw[off:], ref)
		}
		for off, x := range map[int]uint32{4: kind, 16: n, 20: limit, 24: width} {
			le.PutUint32(raw[off:], x)
		}
		p, e := parseThinNode(raw, 1, 100, int(width))
		if e != nil {
			return
		}
		if uint32(len(p.Keys)) != n || len(p.Values)+len(p.Children) != len(p.Keys) || kind != 1 && kind != 2 {
			t.Fatal(p)
		}
		for _, child := range p.Children {
			if child == 0 || child >= 100 || kind != 1 {
				t.Fatal(p)
			}
		}
		for _, v := range p.Values {
			if len(v.raw) != int(width) || v.at < thinPage+32 || v.at+int64(width) > 2*thinPage || kind != 2 {
				t.Fatal(p)
			}
		}
	})
}
