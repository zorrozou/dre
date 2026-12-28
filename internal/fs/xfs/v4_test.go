package xfs

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestDenseClusterStart(t *testing.T) {
	g := geometry{inopb: 8, inoalign: 2}
	for _, n := range []uint32{0, 64, 96, 160, 256} {
		if !g.chunkStart(n) {
			t.Fatal(n)
		}
	}
	for _, n := range []uint32{1, 8, 88, 95, 97, 104} {
		if g.chunkStart(n) {
			t.Fatal(n)
		}
	}
	g.sparse = true
	if g.chunkStart(96) || !g.chunkStart(128) {
		t.Fatal("sparse alignment")
	}
	g = geometry{inopb: 128}
	if g.chunkStart(32) || !g.chunkStart(64) {
		t.Fatal("multiple chunks per block")
	}
}

func FuzzChunkSlots(f *testing.F) {
	for _, n := range []uint16{0, 31, 32, 63, 64, 95, 96, 127, 128, 159, 160, 191, 256, 383, 384, 4095} {
		f.Add(n, uint16(0), uint64(1), byte(0))
	}
	f.Fuzz(func(t *testing.T, n, holes uint16, free uint64, shift byte) {
		base := uint32(shift) * 8
		rows := []chunk{{first: base, holes: holes, free: free}, {first: base + 64, free: ^free}, {first: base + 192, free: free, holes: ^holes}}
		d := disk{geometry: geometry{ags: 2, agbits: 9, inobits: 3}, groups: []ag{{}, {filesOK: true, inodes: rows}}}
		valid, released := d.slot(uint64(n) + 4096)
		for _, row := range rows {
			for j := 0; j < 64; j++ {
				if row.first+uint32(j) != uint32(n) {
					continue
				}
				v := (row.holes>>uint(j/4))&1 == 0
				u := (row.free>>uint(j))&1 != 0
				if v != valid || u != released {
					t.Fatal(n, row, j, valid, released)
				}
				return
			}
		}
		if valid || released {
			t.Fatal("outside all chunks", n)
		}
	})
}

func sampleV2(o binary.ByteOrder, flush uint16, size uint32, gen uint32, uid uint32) []byte {
	b := make([]byte, 96)
	o.PutUint16(b, 0x494e)
	o.PutUint16(b[2:], 0x8180)
	b[4], b[5] = 2, extents
	o.PutUint32(b[8:], uid)
	o.PutUint32(b[16:], 1)
	o.PutUint16(b[30:], flush)
	o.PutUint32(b[36:], 537)
	o.PutUint64(b[56:], uint64(size))
	o.PutUint64(b[64:], 1)
	o.PutUint32(b[76:], 1)
	o.PutUint32(b[92:], gen)
	return b
}

// Each pair is an independent disk and log encoding, not a round trip
// through the implementation. Change a core or direct extent byte on
// exactly one side, or leave both unmodified.
func FuzzV2Terminal(f *testing.F) {
	for _, i := range []uint16{0, 4, 30, 31, 48, 52, 56, 80, 95, 96, 111, 112, 115} {
		f.Add(uint16(3), uint32(4093), uint32(243), uint32(502), i, byte(0))
	}
	f.Add(uint16(math.MaxUint16), uint32(1), uint32(4), uint32(51), uint16(122), byte(0))
	f.Fuzz(func(t *testing.T, flush uint16, size, gen, uid uint32, at uint16, bit byte) {
		diskCore := sampleV2(be, flush+1, size, gen, uid)
		logCore := sampleV2(le, flush, size, gen, uid)
		diskBody := bytes.Repeat([]byte{0x13}, 16)
		logBody := bytes.Clone(diskBody)
		idx := int(at % 128)
		change := byte(1 << (bit % 8))
		switch {
		case idx < 96:
			if bit&8 == 0 {
				diskCore[idx] ^= change
			} else {
				logCore[idx] ^= change
			}
		case idx < 112:
			diskBody[idx-96] ^= change
		}
		valid := idx >= 112 && flush != math.MaxUint16
		now, e := decodeV2(diskCore, 31, be)
		prior, e2 := decodeV2(logCore, 31, le)
		if e != nil || e2 != nil {
			if valid {
				t.Fatal(e, e2)
			}
			return
		}
		now.body = diskBody
		prior.body = logBody
		prior.lsn = 1<<32 | 1
		d := disk{v4History: map[uint64][]inode{31: {prior}}}
		got, err := d.v4Terminal(now)
		if valid != (err == nil) || valid && (got.lsn != prior.lsn || got.gen != gen || got.size != int64(size) || !bytes.Equal(got.body, logBody)) {
			t.Fatal(idx, flush, err, got)
		}
	})
}

func TestV2DoesNotBorrow(t *testing.T) {
	raw := sampleV2(be, 2, 4096, 25, 0)
	log := sampleV2(le, 1, 4096, 25, 0)
	d := disk{geometry: geometry{v4: true}}
	now, e := d.decodeCore(raw, 11, be)
	before, e2 := d.decodeCore(log, 11, le)
	if e != nil || e2 != nil {
		t.Fatal(e, e2)
	}
	now.body = make([]byte, 16)
	before.body = make([]byte, 16)
	before.lsn = 1<<32 | 32
	earlier := before
	earlier.lsn--
	for _, bad := range []func(*inode){
		func(p *inode) { p.number++ },
		func(p *inode) { p.lsn = 0 },
		func(p *inode) { p.lsn = earlier.lsn },
		func(p *inode) { p.body = nil },
		func(p *inode) { p.body = p.body[:15] },
	} {
		h := before
		bad(&h)
		d.v4History = map[uint64][]inode{11: {h, earlier}}
		if _, e := d.v4Terminal(now); e == nil {
			t.Fatal("borrowed an older value")
		}
	}
	if _, e := (&disk{}).decodeCore(raw, 11, be); e == nil {
		t.Fatal("V2 accepted by V5")
	}
	if _, e := d.decodeCore(log[:95], 11, le); e == nil {
		t.Fatal("short core accepted")
	}
}
