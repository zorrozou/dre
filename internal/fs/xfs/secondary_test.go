package xfs

import (
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestSecondaryRequiresCorroboration(t *testing.T) {
	ctx := t.Context()
	image := make([]byte, 1<<16)
	m := func(n int64) f.Member {
		t.Helper()
		v, e := f.ReaderView("data", "fixture", bytes.NewReader(image), n, nil)
		if e != nil {
			t.Fatal(e)
		}
		return f.Member{ID: "data", Role: "data", Size: n, Version: "fixture", View: v}
	}
	seed := firstAG{sector: 512, blocks: 8}
	check := func(at, sector int64) {
		b := image[at : at+sector]
		copy(b, "XAGI")
		be.PutUint32(b[4:], 1)
		be.PutUint32(b[12:], uint32(seed.blocks))
		b[296] = 1
		le.PutUint32(b[312:], crc32.Checksum(b, table))
	}
	check(1024, 512)
	source := m(int64(len(image)))
	got, yes, e := firstGroup(ctx, source)
	if e != nil || !yes || got.blocks != 8 || got.sector != 512 || got.meta[0] != 1 {
		t.Fatal(got, yes, e)
	}
	v, e := f.NewVolume("capture", "v1", []f.Member{source})
	if e != nil {
		t.Fatal(e)
	}
	p, e := (Driver{backup: true}).Probe(ctx, v)
	if e != nil || !p.Matched || p.Unsupported == "" {
		t.Fatal(p, e)
	}
	check(4096, 2048)
	if _, yes, e = firstGroup(ctx, source); e != nil || yes {
		t.Fatal(yes, e)
	}
	if _, _, e = backupStride(ctx, m(math.MaxInt64), seed); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e = backupStride(c, source, seed); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestSecondaryHeaderAndLayout(t *testing.T) {
	header := make([]byte, 512)
	copy(header, "XFSB")
	be.PutUint32(header[4:], 4096)
	be.PutUint64(header[8:], 98304)
	header[32] = 1
	be.PutUint64(header[48:], 2<<15|8)
	be.PutUint64(header[56:], math.MaxUint64)
	be.PutUint32(header[84:], 24576)
	be.PutUint32(header[88:], 4)
	be.PutUint32(header[96:], 16384)
	be.PutUint16(header[100:], 5)
	be.PutUint16(header[102:], 512)
	be.PutUint16(header[104:], 512)
	be.PutUint16(header[106:], 8)
	header[120], header[121], header[122], header[123], header[124], header[126] = 12, 9, 9, 3, 15, 1
	le.PutUint32(header[224:], crc32.Checksum(header, table))
	for i := 0; i <= len(header); i++ {
		for _, secondary := range []bool{false, true} {
			g, p, e := decodeSB(header[:i], 384<<20, secondary)
			if e != nil || (p.Matched && p.Unsupported == "") != (secondary && i == 512) || secondary && i == 512 && g.root != 0 {
				t.Fatalf("size %d secondary %t: %+v %v", i, secondary, p, e)
			}
		}
	}
	for i := 0; i < 264; i++ {
		b := bytes.Clone(header)
		b[i] ^= 1
		stable := i < 56 || i >= 80 && i < 108 || i >= 120 && i < 126 || i >= 180 && i < 220 || i >= 248
		if bytes.Equal(stableFields(header), stableFields(b)) == stable {
			t.Fatal(i)
		}
		if _, p, e := decodeSB(b, 384<<20, true); e != nil || p.Matched && p.Unsupported == "" {
			t.Fatal(i, p, e)
		}
	}
}
