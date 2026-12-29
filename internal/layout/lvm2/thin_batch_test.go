package lvm2

import (
	"bytes"
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func batchVolume(s content.View, unit, length int64, runs []thinRun) *thinView {
	return &thinView{
		d:    c.ViewDescriptor{ID: "selected", Read: c.Span{Length: length}},
		data: s, runs: runs, info: c.LVMThin{Chunk: unit, Metadata: "meta", Data: "pool", Root: 2},
		allocated: map[uint64]thinAllocation{0: {page: 9, bits: bytes.Repeat([]byte{0xff}, thinBitmapBlocks/4)}},
	}
}

func TestThinAllocationBoundaries(t *testing.T) {
	const unit = 64 << 10
	const end = 13*unit - 3
	drive := &snapshotDisk{t: t, value: 'a', deny: []c.Span{{Offset: 5 * unit, Length: 2 * unit}, {Offset: 8 * unit, Length: 2 * unit}}}
	source := drive.source(c.ViewDescriptor{ID: "pool", Read: c.Span{Length: 13 * unit}}, nil, 0)
	// Physically adjacent mappings end at two different leaf pages.
	v := batchVolume(source, unit, end, []thinRun{{0, 4, 0, 4000}, {4, 8, 4, 6000}, {8, 9, thinUnknown, 8192}, {10, 13, 10, 15000}})
	v.allocated[0].bits[1] = 0xc3
	w := c.Span{Offset: 39, Length: end - 39}
	at := w.Offset
	var got []string
	err := v.Read(context.Background(), w, func(p content.Piece) error {
		block := p.Offset / unit
		m := p.Mapping
		if p.Offset != at || m == nil || m.Logical != at || m.View != "selected" || m.Table != "meta" || p.End() > (block+1)*unit || !w.Contains(p.Span) {
			t.Fatal(p.Extent, m)
		}
		got = append(got, m.Kind)
		record := int64(4000) + 8*block
		switch {
		case block >= 10:
			record = 15000 + 8*(block-10)
		case block == 9 || block == 8:
			record = 8192
		case block >= 4:
			record = 6000 + 8*(block-4)
		}
		if m.Record != record {
			t.Fatal(block, m, record)
		}
		if block == 5 || block == 6 || block == 8 {
			if p.State != c.Missing || len(p.Bytes) > 0 || p.SourceID != "" {
				t.Fatal(p)
			}
		} else if block == 9 {
			if p.State != c.Zero || int64(len(p.Bytes)) != p.Length || bytes.Count(p.Bytes, []byte{0}) != len(p.Bytes) {
				t.Fatal(p.Extent)
			}
		} else if p.State != c.Data || p.Physical != at || m.Address != at || m.Parent != "pool" || bytes.Count(p.Bytes, []byte{'a'}) != int(p.Length) {
			t.Fatal(p.Extent)
		}
		at = p.End()
		return nil
	})
	want := []c.Span{{Offset: 39, Length: 4*unit - 39}, {Offset: 4 * unit, Length: unit}, {Offset: 7 * unit, Length: unit}, {Offset: 10 * unit, Length: 3*unit - 3}}
	kinds := []string{"thin-data", "thin-data", "thin-data", "thin-data", "thin-data", "thin-unverified", "thin-unverified", "thin-data", "thin-unknown", "thin-zero", "thin-data", "thin-data", "thin-data"}
	if err != nil || at != end || !slices.Equal(got, kinds) || !slices.Equal(drive.calls, want) {
		t.Fatal(at, err, got, drive.calls)
	}
}

func TestThinBatchedStops(t *testing.T) {
	const unit = 64 << 10
	const end = 35 * unit
	const first = 1 << 20
	const cut = first + unit + 71
	abort := errors.New("consumer stopped")
	for _, mode := range []string{"all", "cancel", "emit", "budget", "outside"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := c.Span{Length: end}
			var limit int64
			var want error
			returned, read, calls := int64(end), int64(end), 3
			switch mode {
			case "cancel":
				want, returned, read, calls = context.Canceled, unit, first, 1
			case "emit":
				want, returned, read, calls = abort, unit, first, 1
			case "budget":
				want, returned, read, calls, limit = c.ErrBudget, cut, cut, 2, cut
			case "outside":
				w.Length++
				want, returned, read, calls = c.ErrRange, 0, 0, 0
			}
			drive := &snapshotDisk{t: t}
			source := drive.source(c.ViewDescriptor{ID: "pool", Read: c.Span{Length: end}}, nil, limit)
			v := batchVolume(source, unit, end, []thinRun{{0, 35, 0, 1024}})
			var delivered int64
			err := v.Read(ctx, w, func(p content.Piece) error {
				if p.Offset != delivered || p.Length > unit || p.Mapping.Record != 1024+8*(p.Offset/unit) {
					t.Fatal(p.Extent)
				}
				delivered = p.End()
				if mode == "cancel" {
					cancel()
				}
				if mode == "emit" {
					return abort
				}
				return nil
			})
			if !errors.Is(err, want) || returned != delivered || len(drive.calls) != calls || source.ReadBytes() != read {
				t.Fatal(err, delivered, drive.calls, source.ReadBytes())
			}
			for _, p := range drive.calls {
				if p.Length > first || !w.Contains(p) {
					t.Fatal(p)
				}
			}
		})
	}
}

func TestThinBatchEquivalent(t *testing.T) {
	rng := rand.New(rand.NewPCG(64, 7))
	for _, unit := range []int64{64 << 10, 192 << 10, 2 << 20} {
		count := int64(24)
		if unit > 1<<20 {
			count = 5
		}
		end := unit * count
		// A non-zero physical displacement and faults both within and
		// spanning leaf entries expose incorrect suffix or record rebasing.
		gap := c.Span{Offset: 3*unit - 17, Length: 190}
		fault := c.Span{Offset: 4*unit + 512, Length: 512}
		drive := &snapshotDisk{t: t, value: 's', deny: []c.Span{gap}, fault: fault}
		src := drive.source(c.ViewDescriptor{ID: "pool", Read: c.Span{Length: end + unit}}, []c.Span{gap}, 0)
		v := batchVolume(src, unit, end, []thinRun{{0, uint64(count), 1, 3736}})
		one := *v
		one.runs = nil
		for j := uint64(0); j < uint64(count); j++ {
			one.runs = append(one.runs, thinRun{j, j + 1, int64(j + 1), 3736 + 8*int64(j)})
		}
		collect := func(view *thinView, w c.Span) []c.Extent {
			var out []c.Extent
			at := w.Offset
			err := view.Read(context.Background(), w, func(p content.Piece) error {
				if p.Offset != at || !w.Contains(p.Span) || p.Physical != at+unit || p.End() > (p.Offset/unit+1)*unit || p.Mapping.Record != 3736+8*(at/unit) {
					t.Fatal(p.Extent, w)
				}
				want := c.Data
				if gap.Contains(c.Span{Offset: p.Physical, Length: p.Length}) {
					want = c.Missing
				}
				if fault.Contains(c.Span{Offset: p.Physical, Length: p.Length}) {
					want = c.Unreadable
				}
				if p.State != want || want == c.Data && bytes.Count(p.Bytes, []byte{'s'}) != int(p.Length) || want != c.Data && len(p.Bytes) != 0 {
					t.Fatal(w, p.Extent, want)
				}
				out = content.AppendExtent(out, p.Extent)
				at = p.End()
				return nil
			})
			if err != nil || at != w.End() {
				t.Fatal(err, w, at)
			}
			return out
		}
		for j := 0; j < 48; j++ {
			off := rng.Int64N(end)
			w := c.Span{Offset: off, Length: 1 + rng.Int64N(min(2<<20, end-off))}
			if j == 0 {
				w = c.Span{Offset: 53, Length: end - 94}
			}
			a, b := collect(v, w), collect(&one, w)
			if !reflect.DeepEqual(a, b) {
				t.Fatal(unit, w, a, b)
			}
		}
	}
}

func FuzzThinAdjacent(f *testing.F) {
	f.Add(uint64(0), uint32(8388607), uint16(0), byte(65), byte(1), uint32(0))
	f.Add(uint64(math.MaxInt64-65537), uint32(73719), uint16(16319), byte(8), byte(2), uint32(2))
	f.Add(uint64(0), uint32(1<<20), uint16(16315), byte(16), byte(0), uint32(25))
	f.Fuzz(func(t *testing.T, start uint64, size uint32, physical uint16, blocks, scale byte, missing uint32) {
		unit := (1 + int64(scale%24)) << 16
		offset := int64(start % math.MaxInt64)
		remaining := min(int64(size%(8<<20))+1, math.MaxInt64-offset)
		off := offset % unit
		first := min(remaining, unit-off)
		lo := uint64(offset / unit)
		n := uint64(blocks%32) + 1
		data := uint64(physical % thinBitmapBlocks)
		r := thinRun{lo, lo + n, int64(data), 128}
		var a, b [thinBitmapBlocks / 4]byte
		table := map[uint64]thinAllocation{0: {bits: a[:]}, 1: {bits: b[:]}}
		v := thinView{allocated: table, info: c.LVMThin{Chunk: unit}}
		for i := uint64(0); i < n; i++ {
			if i > 0 && missing&(1<<i) != 0 {
				continue
			}
			j := data + i
			table[j/thinBitmapBlocks].bits[(j%thinBitmapBlocks)/4] |= 1 << (2 * (j % 4))
		}
		length := v.adjacent(r, lo, data, first, remaining)
		end := min(remaining, int64(n)*unit-off)
		for j := uint64(1); j < n; j++ {
			if missing&(1<<j) != 0 {
				end = min(end, int64(j)*unit-off)
			}
		}
		want := first
		for want < end {
			next := min(end, want+unit)
			if next > 1<<20 {
				break
			}
			want = next
		}
		if length != want || length <= 0 || length > remaining {
			t.Fatal(unit, data, n, offset, remaining, missing, length, want)
		}
	})
}

func TestThinMissingNextBitmap(t *testing.T) {
	const unit = 64 << 10
	const start = (thinBitmapBlocks - 1) * unit
	drive := &snapshotDisk{t: t, deny: []c.Span{{Offset: start + unit, Length: 2 * unit}}}
	src := drive.source(c.ViewDescriptor{ID: "pool", Read: c.Span{Length: start + 3*unit}}, nil, 0)
	v := batchVolume(src, unit, 3*unit, []thinRun{{0, 3, thinBitmapBlocks - 1, 7312}})
	var seen int
	err := v.Read(context.Background(), v.d.Read, func(p content.Piece) error {
		if p.Offset != int64(seen)*unit || p.Length != unit || p.Mapping.Record != 7312+8*int64(seen) {
			t.Fatal(p.Extent)
		}
		if seen == 0 {
			if p.State != c.Data || p.Physical != start {
				t.Fatal(p.Extent)
			}
		} else if p.State != c.Missing || p.Mapping.Kind != "thin-unverified" || len(p.Bytes) != 0 {
			t.Fatal(p.Extent)
		}
		seen++
		return nil
	})
	if err != nil || seen != 3 || !slices.Equal(drive.calls, []c.Span{{Offset: start, Length: unit}}) {
		t.Fatal(err, seen, drive.calls)
	}
}
