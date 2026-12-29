package lvm2

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type snapshotDisk struct {
	t     *testing.T
	value byte
	deny  []c.Span
	calls []c.Span
	fault c.Span
}

func (s *snapshotDisk) ReadAt(b []byte, off int64) (int, error) {
	w := c.Span{Offset: off, Length: int64(len(b))}
	for _, x := range s.deny {
		if off < x.End() && x.Offset < w.End() {
			s.t.Fatalf("unexpected %v across %v", w, x)
		}
	}
	s.calls = append(s.calls, w)
	if s.fault.Valid() && off < s.fault.End() && s.fault.Offset < w.End() {
		return 0, errors.New("simulated device error")
	}
	for i := range b {
		b[i] = s.value
	}
	return len(b), nil
}

func (s *snapshotDisk) source(desc c.ViewDescriptor, gaps []c.Span, budget int64) *content.Source {
	src, err := content.NewSource(s, desc.ID, desc, gaps, 2<<20, budget)
	if err != nil {
		s.t.Fatal(err)
	}
	return src
}

func TestClassicBoundaries(t *testing.T) {
	const unit = 4096
	const middle = 1 << 20
	const first = middle - unit
	const end = 3*middle + 513
	origin := &snapshotDisk{t: t, value: 'a', deny: []c.Span{{Offset: first, Length: 2 * unit}}}
	cow := &snapshotDisk{t: t, value: 'b', deny: []c.Span{{Length: 2 * unit}}}
	v := classicView{
		d:      c.ViewDescriptor{ID: "snapshot", Read: c.Span{Length: end}},
		origin: origin.source(c.ViewDescriptor{ID: "o", Read: c.Span{Length: end}}, nil, 0),
		store:  cow.source(c.ViewDescriptor{ID: "c", Read: c.Span{Length: 4 * unit}}, nil, 0),
		unit:   unit, data: map[int64]exception{255: {2, unit}, 256: {3, unit + 16}},
		view: "snapshot", originName: "o", storeName: "c",
	}
	w := c.Span{Offset: 37, Length: end - 37}
	pos := w.Offset
	err := v.Read(context.Background(), w, func(p content.Piece) error {
		m := p.Mapping
		if pos != p.Offset || p.State != c.Data || m == nil || m.Logical != pos || m.Address != p.Physical || p.SourceID != m.Parent || m.View != "snapshot" || m.Next != nil {
			t.Fatalf("%v %v", p.Extent, m)
		}
		want := byte('a')
		if first <= pos && pos < first+2*unit {
			want = 'b'
			if m.Kind != "snapshot-cow" || m.Record != unit+(pos-first)/unit*16 || m.Table != "c" || m.Parent != "c" || m.Address != 2*unit+pos-first {
				t.Fatal(m)
			}
		} else if m.Kind != "snapshot-origin" || m.Parent != "o" || m.Address != pos || m.Record != 0 || m.Table != "" {
			t.Fatal(m)
		}
		if bytes.Count(p.Bytes, []byte{want}) != int(p.Length) {
			t.Fatal(p.Span)
		}
		pos = p.End()
		return nil
	})
	wantOrigin := []c.Span{{Offset: 37, Length: first - 37}, {Offset: middle + unit, Length: middle}, {Offset: 2*middle + unit, Length: end - 2*middle - unit}}
	wantCow := []c.Span{{Offset: 2 * unit, Length: unit}, {Offset: 3 * unit, Length: unit}}
	if err != nil || pos != end || !slices.Equal(origin.calls, wantOrigin) || !slices.Equal(cow.calls, wantCow) {
		t.Fatal(err, pos, origin.calls, cow.calls)
	}
}

func TestClassicDamagedSources(t *testing.T) {
	const unit = 4096
	const off = 73
	const end = 96*unit - 55
	const saved = 29 * unit
	origin := &snapshotDisk{t: t, value: 'o', fault: c.Span{Offset: saved - 512, Length: 512}, deny: []c.Span{{Offset: saved, Length: unit}}}
	cow := &snapshotDisk{t: t, value: 'c', fault: c.Span{Offset: 3*unit + 512, Length: 512}}
	missing := c.Span{Offset: 83*unit + 11, Length: 73}
	origin.deny = append(origin.deny, missing)
	a := origin.source(c.ViewDescriptor{ID: "origin", Read: c.Span{Length: end}}, []c.Span{missing}, 0)
	b := cow.source(c.ViewDescriptor{ID: "exceptions", Read: c.Span{Length: 4 * unit}}, nil, 0)
	v := classicView{
		d:      c.ViewDescriptor{ID: "snap", Read: c.Span{Length: end}},
		origin: a, store: b, unit: unit, data: map[int64]exception{29: {3, unit}},
		originName: "origin", storeName: "exceptions", view: "snap",
	}
	w := c.Span{Offset: off, Length: end - off}
	want := bytes.Repeat([]byte{'o'}, end)
	copy(want[saved:], bytes.Repeat([]byte{'c'}, unit))
	clear(want[saved-512 : saved])
	clear(want[saved+512 : saved+1024])
	clear(want[missing.Offset:missing.End()])
	var losses []c.Span
	cursor := w.Offset
	err := v.Read(context.Background(), w, func(p content.Piece) error {
		if p.Offset != cursor || p.Mapping == nil || p.Mapping.Logical != p.Offset {
			t.Fatal(p.Extent)
		}
		if p.State == c.Data {
			if !bytes.Equal(p.Bytes, want[cursor:p.End()]) {
				t.Fatal(p.Extent)
			}
		} else {
			if len(p.Bytes) != 0 || p.State != c.Unreadable && p.State != c.Missing {
				t.Fatal(p.Extent)
			}
			if (p.State == c.Missing) != (p.Span == missing) {
				t.Fatal(p.Extent)
			}
			if cursor >= saved && cursor < saved+unit {
				if p.SourceID != "exceptions" || p.Physical != cow.fault.Offset || p.Mapping.Record != unit {
					t.Fatal(p.Extent)
				}
			} else if p.SourceID != "origin" || p.Physical != cursor {
				t.Fatal(p.Extent)
			}
			losses = append(losses, p.Span)
		}
		cursor = p.End()
		return nil
	})
	expected := []c.Span{origin.fault, {Offset: saved + 512, Length: 512}, missing}
	if err != nil || cursor != end || !slices.Equal(losses, expected) || a.ReadBytes() != w.Length-unit-512-missing.Length || b.ReadBytes() != unit-512 {
		t.Fatal(err, losses, cursor, a.ReadBytes(), b.ReadBytes())
	}
}

func TestClassicOriginStops(t *testing.T) {
	const size = 16 << 20
	const bound = 1 << 20
	for _, unit := range []int64{4096, 65536, 16 << 20} {
		for _, kind := range []string{"cancel", "emit", "budget", "outside"} {
			t.Run(kind, func(t *testing.T) {
				d := c.ViewDescriptor{ID: "vol", Read: c.Span{Length: size}}
				drive := &snapshotDisk{t: t, value: 1}
				var limit int64
				if kind == "budget" {
					limit = bound + 357
				}
				v := classicView{d: d, unit: unit, originName: "v", view: "snap", origin: drive.source(d, nil, limit)}
				w := c.Span{Offset: 45, Length: size - 45}
				stop := errors.New("stop")
				want := stop
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				switch kind {
				case "cancel":
					want = context.Canceled
				case "outside":
					w.Length++
					want = c.ErrRange
				case "budget":
					want = c.ErrBudget
				}
				var count int64
				err := v.Read(ctx, w, func(p content.Piece) error {
					if p.Length > bound || p.Offset != w.Offset+count {
						t.Fatal(p.Span)
					}
					count += p.Length
					if kind == "cancel" {
						cancel()
					}
					if kind == "emit" {
						return stop
					}
					return nil
				})
				if !errors.Is(err, want) {
					t.Fatal(unit, err, want)
				}
				n, total := 1, int64(bound)
				if kind == "budget" {
					n, total = 2, limit
				}
				if kind == "outside" {
					n, total = 0, 0
				}
				if count != total || len(drive.calls) != n {
					t.Fatal(count, drive.calls)
				}
			})
		}
	}
}

func FuzzClassicOriginLength(f *testing.F) {
	f.Add(uint64(4095), uint32(9024), byte(0), uint16(1), uint16(2))
	f.Add(uint64(math.MaxInt64-65535), uint32(65534), byte(1), uint16(0), uint16(0))
	f.Add(uint64(31), uint32(3<<20), byte(12), uint16(0), uint16(0))
	f.Fuzz(func(t *testing.T, start uint64, length uint32, shift byte, a, b uint16) {
		u := int64(4096) << (shift % 13)
		off := int64(start % math.MaxInt64)
		remaining := min(int64(length)%(4<<20)+1, math.MaxInt64-off)
		chunk := off / u
		v := classicView{unit: u, data: map[int64]exception{}}
		for _, delta := range []uint16{a, b} {
			if d := int64(delta) % 400; d != 0 {
				v.data[chunk+d] = exception{2, u}
			}
		}
		n := v.originLength(chunk, min(u-off%u, remaining), remaining)
		end := off + min(remaining, 1<<20)
		for i := range v.data {
			if i <= math.MaxInt64/u {
				end = min(end, i*u)
			}
		}
		if n <= 0 || n != end-off {
			t.Fatalf("offset=%d length=%d unit=%d exceptions=%v got=%d want=%d", off, remaining, u, v.data, n, end-off)
		}
	})
}
