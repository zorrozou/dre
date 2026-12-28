package ext4

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestFormerOrphanPageIdentity(t *testing.T) {
	d := &disk{geometry: testTableGeometry()}
	in := inode{num: 12, seed: 34}
	page := make([]byte, d.block)
	le.PutUint32(page[8:], 15)
	le.PutUint32(page[1016:], orphanTailMagic)
	b := int64(1<<32 + 47)
	le.PutUint32(page[1020:], rawCRC(numbered(numbered(in.seed, 47), 1), page[:1016]))
	orig := bytes.Clone(page)
	if e := d.checkOrphanPage(in, b, page); e != nil || !bytes.Equal(orig, page) {
		t.Fatal(e)
	}
	for _, x := range []int64{47, b - 1, b + 1} {
		if e := d.checkOrphanPage(in, x, page); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(e)
		}
	}
	for _, at := range []int{0, 8, 1015, 1016, 1023} {
		page[at] ^= 1
		if e := d.checkOrphanPage(in, b, page); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(at, e)
		}
		page[at] ^= 1
	}
	if d.checkOrphanPage(in, b, page[:1023]) == nil {
		t.Fatal("short")
	}
}

func FuzzFormerOrphanMapping(fz *testing.F) {
	seed := make([]byte, 60)
	le.PutUint16(seed, 0xf30a)
	le.PutUint16(seed[2:], 1)
	le.PutUint16(seed[4:], 4)
	le.PutUint16(seed[16:], 1)
	le.PutUint32(seed[20:], 17)
	fz.Add(seed, uint32(3011), uint32(2), uint32(0))
	fz.Add([]byte{}, uint32(0), uint32(0), uint32(inlineFlag))
	fz.Fuzz(func(t *testing.T, data []byte, size, sectors, flags uint32) {
		g := testTableGeometry()
		g.inodeSize = 256
		d := &disk{geometry: g, member: f.Member{ID: "member", Role: "data", Size: g.blocks * g.block}, reservedBlocks: map[int64]bool{56: true}}
		w := &orphanWalk{d: d, readPage: func(_ context.Context, b int64) ([]byte, int64, error) { return nil, 0, f.ErrGap }}
		raw := make([]byte, 256)
		copy(raw[40:100], data)
		le.PutUint16(raw[128:], 32)
		le.PutUint32(raw[28:], sectors)
		if flags&1 == 0 {
			flags = extentFlag
		}
		in := inode{num: 14, kind: modeFile, size: int64(size), flags: flags, bytes: raw}
		before := bytes.Clone(raw)
		runs, e := w.mapping(t.Context(), in)
		if !bytes.Equal(before, raw) {
			t.Fatal("mutated inode")
		}
		for _, x := range w.claims {
			if !x.Valid() || x.Offset%g.block != 0 || x.Length%g.block != 0 || x.End() > d.member.Size {
				t.Fatal(x)
			}
			for off := x.Offset; off < x.End(); off += g.block {
				if d.metadataBlock(off / g.block) {
					t.Fatal(x)
				}
			}
		}
		if e != nil {
			return
		}
		pos := int64(0)
		for _, r := range runs {
			if r.Offset != pos || !r.Valid() || r.End() > in.size || r.State != f.Zero && r.State != f.Data {
				t.Fatal(r)
			}
			if r.State == f.Data && (r.Physical <= 0 || r.Physical+r.Length > d.member.Size || r.Member != d.member.ID) {
				t.Fatal(r)
			}
			pos = r.End()
		}
		if pos != in.size || w.blocks*(g.block/512) != int64(sectors) {
			t.Fatal(pos, in.size, w.blocks, sectors)
		}
	})
}
