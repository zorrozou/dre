package squashfs

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A tiny independent stored image. All addresses refer to offsets in this
// image, never to a host directory, and its only ordinary file is "z".
func tiny() []byte {
	b := make([]byte, 206)
	copy(b, "hsqs")
	put16 := func(at int, n uint16) { le.PutUint16(b[at:], n) }
	put32 := func(at int, n uint32) { le.PutUint32(b[at:], n) }
	put64 := func(at int, n uint64) { le.PutUint64(b[at:], n) }
	put32(4, 2)
	put32(12, 4096)
	put16(20, 1)
	put16(22, 12)
	put16(24, 19)
	put16(26, 1)
	put16(28, 4)
	put64(32, 36)
	put64(40, 206)
	put64(48, 198)
	put64(56, ^uint64(0))
	put64(64, 99)
	put64(72, 169)
	put64(80, 192)
	put64(88, ^uint64(0))
	copy(b[96:], "abc")
	put16(99, 0x8000|68)
	put16(101, 2)
	put32(113, 1)
	put32(117, 96)
	put32(121, noFrag)
	put32(129, 3)
	put32(133, storedBit|3)
	put16(137, 1)
	put32(149, 2)
	put32(157, 2)
	put16(161, 24)
	put32(165, 3)
	put16(169, 0x8000|21)
	put32(179, 1)
	put16(187, 2)
	b[191] = 'z'
	put16(192, 0x8000|4)
	put64(198, 192)
	return b
}
func image(t *testing.T, raw []byte) f.Volume {
	t.Helper()
	n := int64(len(raw))
	view, e := f.ReaderView("in", "test", bytes.NewReader(raw), n, nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("in", "test", []f.Member{{ID: "data", Role: "data", Size: n, Version: "1", View: view}})
	if e != nil {
		t.Fatal(e)
	}
	return vol
}
func TestImage(t *testing.T) {
	ctx := t.Context()
	d := Driver{}
	v := image(t, tiny())
	p, e := d.Probe(ctx, v)
	if e != nil || !p.Matched || p.Unsupported != "" {
		t.Fatal(e, p)
	}
	s, e := d.Open(ctx, v, p)
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.Next(ctx, 0, 1)
	if e != nil || len(a.Objects) != 1 || !a.Done || a.Next != 1 || len(a.Issues) != 0 {
		t.Fatal(e, a)
	}
	if a.Objects[0].Links[0].Path != "z" {
		t.Fatal(a)
	}
	view, e := v.MapObject("z", a.Objects[0])
	if e != nil {
		t.Fatal(e)
	}
	b, ok, e := f.Exact(ctx, view, 0, 3)
	if e != nil || !ok || string(b) != "abc" {
		t.Fatal(e, b)
	}
	s, e = d.Open(ctx, v, p)
	if e != nil {
		t.Fatal(e)
	}
	second, e := s.Next(ctx, 0, 16)
	if e != nil || !reflect.DeepEqual(second, a) {
		t.Fatal(e, second)
	}
	end, e := s.Next(ctx, 1, 1)
	if e != nil || !end.Done || len(end.Objects) != 0 {
		t.Fatal(e, end)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = s.Next(cancelCtx, 0, 1); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = s.Next(ctx, 2, 1); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	p.VolumeID = "different"
	if _, e = d.Open(ctx, v, p); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}
func TestDamage(t *testing.T) {
	for _, at := range []int{0, 4, 12, 22, 28, 32, 40, 48, 64, 72, 99, 101, 113, 117, 121, 129, 133, 137, 161, 169, 171, 175, 179, 183, 185, 187, 189, 198} {
		raw := tiny()
		raw[at] ^= 0x80
		ctx := t.Context()
		d := Driver{}
		v := image(t, raw)
		p, e := d.Probe(ctx, v)
		if e != nil {
			t.Fatal(e)
		}
		if !p.Matched || p.Unsupported != "" {
			continue
		}
		s, e := d.Open(ctx, v, p)
		if e != nil {
			t.Fatal(e, at)
		}
		a, e := s.Next(ctx, 0, 1)
		if e != nil || len(a.Objects) > 0 || len(a.Issues) == 0 {
			t.Error(at, e, a)
		}
	}
}
func FuzzSquashFS(fz *testing.F) {
	fz.Add(tiny())
	fz.Add(tiny()[171:192])
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 || len(b) > 65536 {
			return
		}
		_, _ = parseDirectory(b, 20000)
		v := image(t, b)
		ctx := t.Context()
		d := Driver{}
		p, e := d.Probe(ctx, v)
		if e != nil || !p.Matched || p.Unsupported != "" {
			return
		}
		s, e := d.Open(ctx, v, p)
		if e != nil {
			return
		}
		a, e := s.Next(ctx, 0, 1)
		if e != nil {
			return
		}
		for _, o := range a.Objects {
			if o.Status != f.Live || o.Size < 0 || len(o.Links) == 0 {
				t.Fatal(o.Key)
			}
			if o.Size > 0 {
				if _, e := v.MapObject("item", o); e != nil && !errors.Is(e, f.ErrBudget) {
					t.Fatal(o.Key, e)
				}
			}
		}
	})
}
