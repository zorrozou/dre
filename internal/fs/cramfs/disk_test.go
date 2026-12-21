package cramfs

import (
	"bytes"
	"context"
	"encoding/binary"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"hash/crc32"
	"testing"
)

func small() []byte {
	b := make([]byte, 4096)
	put := func(at int, x uint32) { binary.LittleEndian.PutUint32(b[at:], x) }
	put(0, magic)
	put(4, uint32(len(b)))
	put(8, v2|sorted)
	copy(b[16:], "Compressed ROMFS")
	put(44, 3)
	put(64, folder)
	put(68, 32)
	put(72, 76<<4)
	for i := 0; i < 2; i++ {
		at := 76 + i*16
		put(at, regular)
		put(at+8, 1)
		b[at+12] = byte('a' + i)
	}
	put(32, crc32.ChecksumIEEE(b))
	return b
}

func sample(t *testing.T, b []byte, gaps ...f.Span) f.Volume {
	t.Helper()
	view, e := f.ReaderView("source", "1", bytes.NewReader(b), int64(len(b)), gaps)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("volume", "1", []f.Member{{ID: "data", Role: "data", View: view, Size: int64(len(b)), Version: "1"}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}

func TestStructureAndCursor(t *testing.T) {
	b := small()
	ctx := context.Background()
	v := sample(t, b)
	d := Driver{}
	p, e := d.Probe(ctx, v)
	if e != nil || !p.Matched || p.Unsupported != "" {
		t.Fatal(p, e)
	}
	s, e := d.Open(ctx, v, p)
	if e != nil {
		t.Fatal(e)
	}
	for i := uint64(0); i < 2; i++ {
		got, e := s.Next(ctx, i, 1)
		if e != nil || got.Next != i+1 || got.Done != (i == 1) || len(got.Issues) != 0 || len(got.Objects) != 1 || got.Objects[0].Links[0].Path != string(rune('a'+i)) {
			t.Fatal(got, e)
		}
	}
	for _, cur := range []uint64{3, ^uint64(0)} {
		if _, e := s.Next(ctx, cur, 1); e != f.ErrRange {
			t.Fatal(e)
		}
	}
	if _, e := s.Next(ctx, 0, 0); e != f.ErrRange {
		t.Fatal(e)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := s.Next(stopped, 0, 1); e != context.Canceled {
		t.Fatal(e)
	}
	if _, e := d.Open(stopped, v, p); e != context.Canceled {
		t.Fatal(e)
	}
	stale := p
	stale.VolumeID += "!"
	if _, e := d.Open(ctx, v, stale); e != f.ErrCorrupt {
		t.Fatal(e)
	}
	broken := sample(t, b, f.Span{Offset: 90, Length: 1})
	gap, e := d.Open(ctx, broken, p)
	if e != nil {
		t.Fatal(e)
	}
	loss, e := gap.Next(ctx, 0, 4)
	if e != nil || len(loss.Objects) > 0 || !loss.Done || len(loss.Issues) == 0 {
		t.Fatal(loss, e)
	}
}

func TestResealedDirectoryDamage(t *testing.T) {
	ctx := context.Background()
	for _, edit := range []func([]byte){
		func(b []byte) { b[104] = 'a' }, // duplicate
		func(b []byte) { b[88] = 'd' },  // out of order
		func(b []byte) { b[88] = '.' },
		func(b []byte) { b[88] = '/' },
		func(b []byte) { b[88] = 0 },
		func(b []byte) { b[90] = 'b' }, // interior NUL
		func(b []byte) { b[100] = 63 }, // width past parent end
		func(b []byte) { b[84] = 0 },
		func(b []byte) { b[80] = 5 }, // absent page table
		func(b []byte) { b[44] = 4 }, // missing entry
		func(b []byte) { b[44] = 2 }, // extra entry
		func(b []byte) {
			binary.LittleEndian.PutUint32(b[76:], folder)
			b[80] = 32
			binary.LittleEndian.PutUint32(b[84:], 76<<4|1)
			b[44] = 6
		},
	} {
		b := small()
		edit(b)
		clear(b[32:36])
		binary.LittleEndian.PutUint32(b[32:], crc32.ChecksumIEEE(b))
		d, p, e := probe(ctx, sample(t, b))
		if e != nil || d == nil || !p.Matched || d.verify(ctx) != nil {
			t.Fatal(p, e)
		}
		s := &scanner{}
		if err := d.scan(ctx, s, "matched"); err != f.ErrCorrupt {
			t.Fatal(err)
		}
	}
	b := small()
	copy(b[512:], b[:76])
	binary.LittleEndian.PutUint32(b[584:], 588<<4)
	p, e := Driver{}.Probe(ctx, sample(t, b))
	if e != nil || !p.Matched || p.Unsupported == "" {
		t.Fatal(p, e)
	}
}

func FuzzTable(fz *testing.F) {
	fz.Add([]byte{0x80, 1, 0, 0}, uint32(7), uint16(9), uint16(0))
	fz.Add([]byte{0x20, 0, 0, 0xc0}, uint32(9), uint16(9), uint16(7))
	fz.Fuzz(func(t *testing.T, words []byte, n uint32, shift, flags uint16) {
		if len(words) > 8192 {
			return
		}
		b := make([]byte, 16384)
		copy(b[64:], words)
		v := sample(t, b)
		m, _ := v.Single()
		d := &disk{order: binary.LittleEndian, flags: uint32(flags&3)<<8 | extended, m: m, size: int64(len(b))}
		if flags&4 != 0 {
			d.order = binary.BigEndian
		}
		page := int64(512) << (shift % 8)
		size := 1 + int64(n%uint32(min(0xffffff, page*2048)))
		runs, e := d.mapPages(context.Background(), inode{size: size, start: 64}, page, flags&8 != 0)
		if e != nil {
			return
		}
		off := int64(0)
		for _, r := range runs {
			if r.Offset != off || r.Length <= 0 || r.Length > page {
				t.Fatal(r)
			}
			off += r.Length
		}
		if off != size {
			t.Fatal(off, size)
		}
		if _, err := v.Map("pages", size, runs); err != nil {
			t.Fatal(err)
		}
	})
}
