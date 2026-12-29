package xfs

import (
	"bytes"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"testing"
)

func aliasTestGeometry() geometry {
	return geometry{aliasRelease: true, block: 1024, sector: 512, inodeSize: 512, inopb: 2, inoalign: 16, ags: 2, agblocks: 128, blocks: 240, reflink: true}
}

func aliasCreation(ag, first, n uint32) []byte {
	b := make([]byte, 28)
	le.PutUint16(b, 0x123f)
	be.PutUint32(b[4:], ag)
	be.PutUint32(b[8:], first)
	be.PutUint32(b[12:], 64)
	be.PutUint32(b[16:], 512)
	be.PutUint32(b[20:], n)
	return b
}

func TestNarrowAlias(t *testing.T) {
	g := aliasTestGeometry()
	for _, change := range []func(*geometry){
		func(g *geometry) { g.aliasRelease = false }, func(g *geometry) { g.inopb++ },
		func(g *geometry) { g.inoalign = 8 }, func(g *geometry) { g.agblocks-- },
		func(g *geometry) { g.sector = 1024 }, func(g *geometry) { g.inodeSize = 256 },
		func(g *geometry) { g.sparse = true }, func(g *geometry) { g.rmap = true }, func(g *geometry) { g.reflink = false },
	} {
		d := disk{geometry: g}
		change(&d.geometry)
		if d.narrowAlias() {
			t.Fatal("unsupported cluster geometry")
		}
	}
	for _, b := range [][]byte{
		aliasCreation(1, 16, 8), aliasCreation(1, 8, 32), aliasCreation(1, 0, 32),
		aliasCreation(1, 96, 32), aliasCreation(2, 16, 32), aliasCreation(1, 16, 32)[:27],
	} {
		d := disk{geometry: g, releases: newReleaseIndex()}
		if e := d.releaseItem(b, 1, 11); e != nil || !d.releases.invalid || len(d.releases.created) != 0 {
			t.Fatal("creation", b, e)
		}
	}
	ctx := t.Context()
	v, e := f.ReaderView("data", "frozen", bytes.NewReader(nil), g.blocks*g.block, nil)
	if e != nil {
		t.Fatal(e)
	}
	d := disk{geometry: g, releases: newReleaseIndex(), cleanEndpoint: true, m: f.Member{ID: "data", Size: g.blocks * g.block, View: v}}
	if !d.narrowAlias() || d.plainRelease || d.wideRelease {
		t.Fatal("wrong profile")
	}
	if e := d.releaseItem(aliasCreation(1, 16, 32), 1, 10); e != nil || d.releases.invalid || d.releases.created[288] != 10 {
		t.Fatal(d.releases, e)
	}
	a := newDataRelease(&d)
	a.images[spaceImage{1, 10}] = true
	if e := a.finish(ctx, &d, nil); e != nil {
		t.Fatal(e)
	}
	// The 32 KiB allocation begins on a 16 KiB boundary. Check every
	// block of both halves and both adjacent bytes in the data member.
	start := int64(144 * 1024)
	for i := int64(-1); i <= 32; i++ {
		off := start + i*1024
		if i < 0 {
			off = start - 1
		}
		n := 0
		e := a.idx.Visit(ctx, v.Descriptor(), f.Span{Offset: off, Length: 1}, func(_ int, o u.Observation) error {
			if o.Kind != u.Reserved || !o.Confirmed {
				t.Fatal(o)
			}
			n++
			return nil
		})
		if e != nil || n > 1 || (n == 1) != (i >= 0 && i < 32) {
			t.Fatal(i, n, e)
		}
	}
	if e := d.releaseItem(aliasCreation(1, 16, 32), 1, 12); e != nil || d.releases.created[288] != 0 {
		t.Fatal("ambiguous creation", e)
	}
}

func FuzzAliasCreation(f *testing.F) {
	f.Add(uint32(1), uint32(16), uint32(32))
	f.Add(uint32(1), uint32(80), uint32(32))
	f.Add(uint32(1), uint32(96), uint32(32))
	f.Add(uint32(0), uint32(96), uint32(32))
	f.Add(uint32(0), uint32(8), uint32(8))
	f.Fuzz(func(t *testing.T, ag, first, count uint32) {
		d := disk{geometry: aliasTestGeometry(), releases: newReleaseIndex()}
		ok := count == 32 && first != 0 && first%16 == 0 && (ag == 0 && first <= 96 || ag == 1 && first <= 80)
		if e := d.releaseItem(aliasCreation(ag, first, count), 1, 7); e != nil {
			t.Fatal(e)
		}
		m := d.releases.created
		sector := uint64(ag)*256 + uint64(first)*2
		if d.releases.invalid == ok || len(m) > 1 || (m[sector] == 7) != ok || !ok && len(m) > 0 {
			t.Fatal(ag, first, count, m)
		}
	})
}
