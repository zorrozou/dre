package btrfs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestTreeIntervals(t *testing.T) {
	// Compare every sector with a direct interval oracle. Include repeated
	// pages, the first and last sector, adjacent and overlapping nodes.
	for _, sector := range []int64{4096, 8192, 16384, 32768, 65536} {
		for size := sector; size <= 65536; size *= 2 {
			for i := int64(1); i <= 24; i++ {
				pages := []int64{64 * sector, 3 * sector, i * sector, 17 * sector, 3 * sector}
				d := disk{format: format{node: size, sector: sector, root: pages[0], chunks: pages[1]},
					roots: map[uint64]root{7: {edge: edge{address: pages[2]}}}}
				for _, p := range pages[3:] {
					d.reservePage(p)
				}
				d.sealPages()
				if !slices.IsSorted(d.treePages) {
					t.Fatal(d.treePages)
				}
				for at := int64(0); at <= 96*sector; at += sector {
					want := false
					for _, p := range pages {
						want = want || p <= at && at < p+size
					}
					if d.treeSector(at) != want {
						t.Fatal(sector, size, i, at, want)
					}
				}
			}
		}
	}
}

func TestNamedChildrenBeforeTraversal(t *testing.T) {
	d := disk{format: format{sector: 4096, node: 8192, gen: 8}}
	p := make([]byte, d.node)
	le.PutUint32(p[96:], 2)
	for i := range 2 {
		entry := p[header+i*33:]
		le.PutUint64(entry, uint64(i+1))
		le.PutUint64(entry[17:], uint64((i+1)<<20))
		le.PutUint64(entry[25:], 7)
	}
	node, err := d.decode(p, f.Run{}, edge{level: 1, gen: 8})
	if err != nil || len(node.Children) != 2 {
		t.Fatal(node, err)
	}
	// Neither child is read here. Both addresses already have a known role.
	d.sealPages()
	for _, base := range []int64{1 << 20, 2 << 20} {
		if !d.treeSector(base) || !d.treeSector(base+4096) || d.treeSector(base+8192) {
			t.Fatal(base, d.treePages)
		}
	}
}

type sectorReader struct{ calls int }

func (s *sectorReader) ReadAt(dst []byte, pos int64) (int, error) {
	s.calls++
	for i := range dst {
		dst[i] = 0x5a
	}
	return len(dst), nil
}

func testSectors(t *testing.T, physical ...int64) (*mapper, *sectorReader) {
	t.Helper()
	reader := &sectorReader{}
	v := volume(t, reader)
	logical := f.Span{Offset: 1 << 20, Length: 4 * 4096}
	group := chunk{logical: logical, flags: data | metadata}
	for _, p := range physical {
		column := f.Column{Member: "data", Physical: p, State: f.Data}
		view, err := v.MapSections("mixed", logical, []f.Section{{Logical: logical, Columns: []f.Column{column}}})
		if err != nil {
			t.Fatal(err)
		}
		group.mirrors = append(group.mirrors, view)
	}
	d := &disk{vol: v, format: format{sector: 4096, node: 4096}, sections: []chunk{group}}
	return &mapper{d: d, file: file{n: &inode{flags: 1, size: logical.Length}}}, reader
}

func TestDataAndMetadataUnits(t *testing.T) {
	const first = 1 << 20
	ctx := t.Context()
	m, calls := testSectors(t, 2<<20)
	m.d.reservePage(first + 4096)
	m.d.sealPages()
	for i, want := range []f.State{f.Data, f.Missing, f.Data, f.Data} {
		r, err := m.sector(ctx, first+int64(i)*4096)
		if err != nil || r.State != want {
			t.Fatal(r, err)
		}
	}
	if calls.calls != 3 || m.invalid != 1 {
		t.Fatal(calls, m.invalid)
	}
	span := f.Span{Length: 8192}
	if err := m.compressed(ctx, span, first, 8192, 8192, 0, "zlib"); err != nil ||
		len(m.runs) != 1 || m.runs[0].State != f.Missing || m.runs[0].Span != span || !strings.Contains(m.runs[0].Reason, "tree page") {
		t.Fatal(m.runs, err)
	}
	if calls.calls != 4 {
		t.Fatal(calls.calls)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.sector(cancelCtx, first+4096); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPhysicalSuperAndRedundancy(t *testing.T) {
	for _, slot := range superOffsets() {
		for _, size := range []int64{4096, 16384, 65536} {
			for _, shift := range []int64{-size, -1, 0, superBytes - 1, superBytes} {
				runs := []f.Run{{Span: f.Span{Offset: 1 << 20, Length: size}, Physical: slot + shift, Member: "data", State: f.Data}}
				excludeSupers(runs)
				if (runs[0].State == f.Missing) != (shift > -size && shift < superBytes) {
					t.Fatal(slot, size, shift, runs)
				}
			}
		}
	}
	for _, slot := range []int64{mainSuper, 64 << 20} {
		m, reader := testSectors(t, slot, 2<<20)
		dst := make([]byte, 4096)
		r, err := m.readSector(t.Context(), 1<<20, dst)
		if err != nil || r.State != f.Data || r.Physical != 2<<20 || reader.calls != 1 || m.degraded != 1 ||
			!bytes.Equal(dst, bytes.Repeat([]byte{0x5a}, 4096)) || len(m.replicas) != 1 ||
			!strings.Contains(m.replicas[0].Reason, "superblock") {
			t.Fatal(r, err, m.replicas, reader.calls)
		}
		m, reader = testSectors(t, slot)
		r, err = m.sector(t.Context(), 1<<20)
		if err != nil || r.State != f.Missing || reader.calls != 0 {
			t.Fatal(r, err, reader.calls)
		}
	}
}

func TestTreeInventory(t *testing.T) {
	file := fixture(t, "volume.img")
	v := volume(t, file)
	ctx := t.Context()
	drv := Driver{}
	p, e := drv.Probe(ctx, v)
	if e != nil || !p.Matched {
		t.Fatal(p, e)
	}
	it, e := drv.Open(ctx, v, p)
	if e != nil {
		t.Fatal(e)
	}
	d := it.(*scanner).d
	want := os.Getenv("DRE_BTRFS_MIXED")
	mixed := false
	for _, sec := range d.sections {
		if sec.flags&7 == data|metadata {
			mixed = true
			if want == "single" && sec.flags != data|metadata || want == "dup" && sec.flags != data|metadata|dup {
				t.Fatal(want, sec.flags)
			}
		}
	}
	if mixed != (want != "") || !d.treeSector(d.root) || !d.treeSector(d.chunks) || !slices.IsSorted(d.treePages) {
		t.Fatal(mixed, d.treePages)
	}
	for _, r := range d.roots {
		if !d.treeSector(r.address) {
			t.Fatal(r)
		}
	}
	b, e := it.Next(ctx, 0, 128)
	if e != nil || !b.Done || len(b.Objects) != 8 || len(b.Issues) != 0 {
		t.Fatal(e, len(b.Objects), b.Issues)
	}
	t.Logf("BT09 %d reserved tree pages, %d files, mixed=%q", len(d.treePages), len(b.Objects), want)
}
