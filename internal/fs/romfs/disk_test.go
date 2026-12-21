package romfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Volume length is 208 bytes. The remainder is external sector padding
// and must not be considered part of the logical ROMFS volume.
func image() []byte {
	b := make([]byte, 1024)
	copy(b, magic)
	copy(b[16:], "vol")
	put := func(at int, v uint32) { binary.BigEndian.PutUint32(b[at:], v) }
	put(8, 208)
	add := func(at int, mode, target, n uint32, name string) {
		put(at, mode)
		put(at+4, target)
		put(at+8, n)
		copy(b[at+16:], name)
		put(at+12, -sum(b[at:at+32]))
	}
	add(32, 64|9, 32, 0, ".")
	add(64, 96, 32, 0, "..")
	add(96, 128, 128, 0, "alias")
	add(128, 176|2, 0, 3, "entry")
	copy(b[160:], "abc")
	add(176, 2, 0, 0, "empty")
	put(12, -sum(b[:208]))
	return b
}

func volume(t testing.TB, b []byte) f.Volume {
	t.Helper()
	view, e := f.ReaderView("source", "1", bytes.NewReader(b), int64(len(b)), nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("volume", "1", []f.Member{{ID: "data", Role: "data", Version: "1", View: view, Size: int64(len(b))}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}

func TestRootsAndHardLinks(t *testing.T) {
	b := image()
	b[208] = 0x77
	var d Driver
	ctx := t.Context()
	v := volume(t, b)
	p, e := d.Probe(ctx, v)
	if e != nil || !p.Matched || p.BlockSize != 16 {
		t.Fatal(p, e)
	}
	length, e := d.Locate(ctx, v)
	if e != nil || length != 208 {
		t.Fatal(length, e)
	}
	s, e := d.Open(ctx, v, p)
	if e != nil {
		t.Fatal(e)
	}
	first, e := s.Next(ctx, 0, 1)
	if e != nil || first.Next != 1 || first.Done || len(first.Objects) != 1 {
		t.Fatal(first, e)
	}
	x := first.Objects[0]
	if x.Key.Object != "128" || x.Size != 3 || len(x.Links) != 2 || x.Links[0].Path != "alias" || x.Links[1].Path != "entry" || len(x.Runs) != 1 || x.Runs[0].Physical != 160 {
		t.Fatal(x)
	}
	reopened, e := d.Open(ctx, v, p)
	if e != nil {
		t.Fatal(e)
	}
	end, e := reopened.Next(ctx, first.Next, 128)
	if e != nil || !end.Done || end.Next != 2 || len(end.Objects) != 1 || end.Objects[0].Size != 0 || len(end.Objects[0].Runs) != 0 {
		t.Fatal(end, e)
	}
	changed := p
	changed.BlockSize = 0
	if _, e := d.Open(ctx, v, changed); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := d.Locate(stopped, v); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := d.Open(stopped, v, p); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, n := range []int{1, 15, 31, 95, 96, 207} {
		if k, e := d.Locate(ctx, volume(t, b[:n])); e != nil || k != 0 {
			t.Fatal(n, k, e)
		}
	}
	for i := 0; i < 208; i++ {
		b[i] ^= 1
		if k, e := d.Locate(ctx, v); e != nil || k != 0 {
			t.Fatal(i, k, e)
		}
		b[i] ^= 1
	}
}

func TestLinkCacheAndCycles(t *testing.T) {
	nodes := map[int64]record{}
	for i := int64(1); i <= 60000; i++ {
		nodes[i] = record{at: i, target: i + 1, kind: link, name: "a"}
	}
	nodes[60001] = record{at: 60001, kind: regular, name: "b"}
	cache := map[int64]int64{}
	for i := int64(1); i <= 60000; i++ {
		r, e := target(t.Context(), nodes[i], nodes, cache)
		if e != nil || r.at != 60001 || cache[i] != 60001 {
			t.Fatal(i, r, e)
		}
	}
	nodes[60001] = record{at: 60001, kind: link, target: 10, name: "b"}
	if _, e := target(t.Context(), nodes[1], nodes, map[int64]int64{}); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}

func FuzzBounded(fz *testing.F) {
	fz.Add(image())
	fz.Add([]byte(magic))
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 || len(b) > 8192 {
			return
		}
		exercise(t, b)
	})
}

func exercise(t testing.TB, b []byte) {
	t.Helper()
	ctx := t.Context()
	v := volume(t, b)
	d := Driver{}
	n, e := d.Locate(ctx, v)
	if e != nil || n == 0 {
		return
	}
	if n > int64(len(b)) || n < 96 || n%16 != 0 {
		t.Fatal(n)
	}
	p, e := d.Probe(ctx, v)
	if e != nil || !p.Matched || p.BlockSize <= 0 {
		t.Fatal(p, e)
	}
	s, e := d.Open(ctx, v, p)
	if e != nil {
		return
	}
	batch, e := s.Next(ctx, 0, 128)
	if e != nil {
		t.Fatal(e)
	}
	for _, o := range batch.Objects {
		for _, r := range o.Runs {
			if r.Physical < 0 || r.Physical > n-r.Length || r.Length != o.Size {
				t.Fatal(r)
			}
		}
	}
}

// Exercise the parser beyond the checksum gates using reproducible
// structured changes. The normal seed is fully checksummed.
func TestResealedHeaders(t *testing.T) {
	count := 4096
	random := rand.New(rand.NewPCG(81, 146))
	for range count {
		b := image()
		at := []int{32, 64, 96, 128, 176}[random.IntN(5)]
		for range 1 + random.IntN(4) {
			b[at+random.IntN(32)] ^= byte(1 + random.IntN(255))
		}
		put := binary.BigEndian.PutUint32
		put(b[at+12:], 0)
		put(b[at+12:], -sum(b[at:at+32]))
		put(b[12:], 0)
		put(b[12:], -sum(b[:208]))
		exercise(t, b)
	}
}
