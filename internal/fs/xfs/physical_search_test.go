package xfs

import (
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func searchSample(t *testing.T) (*scanner, []byte) {
	t.Helper()
	const size = 128 * 4096
	raw := make([]byte, size)
	meta := []byte("physical-search!")
	for i := 192; i < 194; i++ {
		p := raw[i*512 : (i+1)*512]
		be.PutUint16(p, 0x494e)
		p[4] = 3
		be.PutUint64(p[152:], uint64(i))
		copy(p[160:], meta)
		if i == 192 {
			be.PutUint16(p[2:], regular)
			p[5] = extents
			be.PutUint32(p[16:], 1)
			be.PutUint64(p[56:], 4097)
			be.PutUint64(p[64:], 2)
			be.PutUint32(p[76:], 1)
			be.PutUint32(p[92:], 89)
			be.PutUint64(p[112:], 1<<32|7)
			be.PutUint64(p[144:], 912)
			be.PutUint64(p[184:], 64<<21|2)
		}
		le.PutUint32(p[100:], crc32.Checksum(p, table))
	}
	view, e := f.ReaderView("source", "exact", bytes.NewReader(raw), size, nil)
	if e != nil {
		t.Fatal(e)
	}
	d := &disk{geometry: geometry{id: "example", meta: meta, plainRelease: true, sparse: true, block: 4096, sector: 512,
		inopb: 8, agblocks: 128, ags: 1, blocks: 128, agbits: 7, inobits: 3, inodeSize: 512, inoalign: 8, logstart: 112, logblocks: 16},
		m: f.Member{ID: "source", Size: size, View: view}, groups: []ag{{filesOK: true, spaceOK: true, extents: []region{{24, 32}, {64, 66}}}}, physMeta: &physicalReservations{}}
	s := &scanner{methods: physicalSearch, d: d, hist: map[uint64][]inode{}}
	s.usage, e = s.claims(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	return s, raw
}

func TestSearchRequiresIndependentSupport(t *testing.T) {
	ctx := t.Context()
	s, _ := searchSample(t)
	if e := s.searchPhysical(ctx); e != nil {
		t.Fatal(e)
	}
	b, e := s.Next(ctx, 0, 1)
	if e != nil || len(b.Objects) != 1 || !b.Done || b.Next != 1 {
		t.Fatal(b, e)
	}
	o := b.Objects[0]
	if o.Key.Object != "192" || o.Status != f.Historical || !o.RequirePartial || o.Size != 4097 || len(o.Runs) != 1 || o.Runs[0].Physical != 64*4096 || len(o.Links) != 0 {
		t.Fatal(o)
	}
	if _, e = s.Next(ctx, 2, 1); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if e = s.searchPhysical(stopped); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for name, edit := range map[string]func(*scanner, []byte){
		"lone header":           func(_ *scanner, b []byte) { b[193*512+100] ^= 1 },
		"wrong slot":            func(_ *scanner, b []byte) { copy(b[192*512:193*512], b[193*512:194*512]) },
		"old log block":         func(s *scanner, _ []byte) { s.d.physMeta.ranges = []region{{65, 66}} },
		"current metadata":      func(s *scanner, _ []byte) { s.d.groups[0].system = []region{{31, 32}} },
		"damaged index":         func(s *scanner, _ []byte) { s.d.groups[0].filesOK = false },
		"partial chunk":         func(s *scanner, _ []byte) { s.d.groups[0].extents[0].end-- },
		"contradictory journal": func(s *scanner, _ []byte) { s.hist[192] = []inode{{number: 192, gen: 19}} },
		"foreign UUID":          func(s *scanner, _ []byte) { s.d.meta = bytes.Repeat([]byte{77}, 16) },
		"unreplayed":            func(s *scanner, _ []byte) { s.d.activeTail = 2 },
		"realtime":              func(s *scanner, _ []byte) { s.d.rtBlocks = 1 },
		"secondary":             func(s *scanner, _ []byte) { s.d.secondary = true },
		"external":              func(s *scanner, _ []byte) { s.d.external = true },
		"v4":                    func(s *scanner, _ []byte) { s.d.v4 = true },
		"unknown layout":        func(s *scanner, _ []byte) { s.d.plainRelease = false },
		"quota":                 func(s *scanner, _ []byte) { s.d.quotas[0] = 192 },
	} {
		t.Run(name, func(t *testing.T) {
			s, b := searchSample(t)
			edit(s, b)
			if e := s.searchPhysical(ctx); e != nil {
				t.Fatal(e)
			}
			got, err := s.Next(ctx, 0, 1)
			if err != nil || len(got.Objects) != 0 || !got.Done {
				t.Fatal(got, err)
			}
		})
	}
}

func TestSearchWithReadsAfterTheFirstProbe(t *testing.T) {
	s, raw := searchSample(t)
	// The second half remains independently identifiable after a
	// read error covering the first sector of the group.
	for n := 192; n < 194; n++ {
		p := raw[(n+32)*512 : (n+33)*512]
		copy(p, raw[n*512:(n+1)*512])
		be.PutUint64(p[152:], uint64(n+32))
		clear(p[100:104])
		le.PutUint32(p[100:], crc32.Checksum(p, table))
	}
	v, e := f.ReaderView("source", "exact", bytes.NewReader(raw), int64(len(raw)), []f.Span{{Offset: 192 * 512, Length: 512}})
	if e != nil {
		t.Fatal(e)
	}
	s.d.m.View = v
	if e = s.searchPhysical(t.Context()); e != nil {
		t.Fatal(e)
	}
	b, e := s.Next(t.Context(), 0, 10)
	if e != nil || len(b.Objects) != 1 || b.Objects[0].Key.Object != "224" {
		t.Fatal(b, e)
	}
}
