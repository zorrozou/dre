package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Exercise the evidence threshold directly. A coalesced free-space change
// can cover several objects, but each object needs one full transition.
func TestDataReleaseEvidence(t *testing.T) {
	const b = 4096
	ctx := t.Context()
	v, e := f.ReaderView("data", "snapshot", bytes.NewReader(nil), 128*b, nil)
	if e != nil {
		t.Fatal(e)
	}
	desc := v.Descriptor()
	build := func(items ...u.Observation) *u.Index {
		t.Helper()
		ix, e := u.New(desc, items)
		if e != nil {
			t.Fatal(e)
		}
		return ix
	}
	rr := releaseRange{number: 192, created: 10, cancelled: 40}
	old := inode{number: rr.number, gen: 8, birth: 33, lsn: 10, mode: regular, format: extents, links: 1, size: b + 79, count: 1, body: make([]byte, 16), releaseMapped: true}
	be.PutUint64(old.body[8:], 64<<21|2)
	empty := old
	empty.links, empty.size, empty.count, empty.body, empty.lsn = 0, 0, 0, nil, 20
	end := empty
	end.mode, end.gen, end.lsn = 0, 9, 30
	track := []inode{end, empty, old}

	event := func(block, n int64, k u.Kind, at uint64) u.Observation {
		return u.Observation{Span: f.Span{Offset: block * b, Length: n * b}, Kind: k, Source: "log", At: u.Stamp{Timeline: "xlog/test", Order: at}, Confirmed: true}
	}
	home := event(24, 8, u.Released, 40)
	data := event(64, 2, u.Released, 30)
	first := event(64, 2, u.Released, 20)
	reset := func() (*scanner, *dataRelease) {
		d := &disk{geometry: geometry{id: "test", agblocks: 128, blocks: 128, ags: 1, agbits: 7, inobits: 3, block: b, inodeSize: 512, inopb: 8}, m: f.Member{ID: "data", Size: 128 * b, View: v},
			groups: []ag{{filesOK: true, spaceOK: true, extents: []region{{24, 32}, {64, 66}}}}, cleanEndpoint: true, releases: newReleaseIndex()}
		a := newDataRelease(d)
		d.releases.data = a
		for _, seq := range []uint64{10, 20, 30, 40} {
			a.images[spaceImage{0, seq}] = true
		}
		a.idx = build(home, data)
		return &scanner{d: d, usage: build(), hist: map[uint64][]inode{rr.number: track}}, a
	}
	for _, test := range []struct {
		name   string
		want   uint64
		events []u.Observation
	}{
		{"retirement", 30, []u.Observation{home, data}},
		{"clear", 20, []u.Observation{home, first}},
		{"joint", 30, []u.Observation{home, event(63, 4, u.Released, 30)}},
		{"earlier", 30, []u.Observation{home, event(64, 2, u.Released, 4), event(64, 2, u.Claimed, 10), data}},
		{"no home", 0, []u.Observation{data}},
		{"home wrong time", 0, []u.Observation{event(24, 8, u.Released, 30), data}},
		{"no data", 0, []u.Observation{home}},
		{"short", 0, []u.Observation{home, event(64, 1, u.Released, 30)}},
		{"split", 0, []u.Observation{home, event(64, 1, u.Released, 30), event(65, 1, u.Released, 30)}},
		{"wrong commit", 0, []u.Observation{home, event(64, 2, u.Released, 29)}},
		{"duplicate", 0, []u.Observation{home, first, data}},
		{"reuse", 0, []u.Observation{home, data, event(65, 1, u.Claimed, 31)}},
		{"home reuse", 0, []u.Observation{home, data, event(25, 1, u.Claimed, 41)}},
		{"metadata", 0, []u.Observation{home, data, {Kind: u.Reserved, Span: f.Span{Offset: 66*b - 1, Length: 1}, Source: "buffer", Confirmed: true}}},
		{"unknown", 0, []u.Observation{home, data, {Kind: u.HistoryGap, Span: data.Span, Source: "missing"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, a := reset()
			a.idx = build(test.events...)
			stamp, e := s.checkDataRelease(ctx, rr, old, track)
			if test.want == 0 {
				if !errors.Is(e, f.ErrGap) {
					t.Fatal(stamp, e)
				}
			} else if e != nil || len(stamp) != 1 || stamp[0] != test.want {
				t.Fatal(stamp, e)
			}
		})
	}
	for name, mutate := range map[string]func(*scanner, *dataRelease){
		"missing origin":    func(_ *scanner, a *dataRelease) { delete(a.images, spaceImage{0, 10}) },
		"missing end":       func(_ *scanner, a *dataRelease) { delete(a.images, spaceImage{0, 30}) },
		"occupied end":      func(s *scanner, _ *dataRelease) { s.d.groups[0].extents[1].end = 65 },
		"metadata boundary": func(s *scanner, _ *dataRelease) { s.d.groups[0].system = []region{{65, 66}} },
		"unavailable":       func(s *scanner, _ *dataRelease) { s.d.groups[0].filesOK = false },
		"invalid history":   func(_ *scanner, a *dataRelease) { a.invalid = true },
		"other owner after EOF": func(s *scanner, _ *dataRelease) {
			v := event(65, 1, u.Claimed, 10)
			v.At.Timeline = "xlog"
			v.Owner = "other"
			v.Span = f.Span{Offset: 66*b - 1, Length: 1}
			s.usage = build(v)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, a := reset()
			mutate(s, a)
			if _, ok, e := s.releasedObject(ctx, rr); ok || e != nil {
				t.Fatal("unexpected delivery", e)
			}
			if _, e := s.checkDataRelease(ctx, rr, old, track); !errors.Is(e, f.ErrGap) {
				t.Fatal(e)
			}
		})
	}
	s, a := reset()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = s.checkDataRelease(cancelled, rr, old, track); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	a.idx = build(home, first)
	if _, e = s.checkDataRelease(ctx, rr, old, []inode{end, old}); !errors.Is(e, f.ErrGap) {
		t.Fatal("unwitnessed clear", e)
	}
	t.Run("noncontiguous", func(t *testing.T) {
		// Logical order differs from physical order. The last extent
		// disappears first, and the first one is freed at retirement.
		makeFile := func() inode {
			in := old
			in.size, in.count = 4*b+79, 3
			in.body = make([]byte, 48)
			be.PutUint64(in.body[8:], 80<<21|2)
			be.PutUint64(in.body[16:], 2<<9)
			be.PutUint64(in.body[24:], 64<<21|1)
			be.PutUint64(in.body[32:], 3<<9)
			be.PutUint64(in.body[40:], 66<<21|2)
			return in
		}
		full := makeFile()
		prefix := empty
		prefix.count, prefix.body, prefix.lsn = 2, bytes.Clone(full.body[:32]), 15
		first := event(80, 2, u.Released, 30)
		mid := event(64, 1, u.Released, 20)
		last := event(66, 2, u.Released, 15)
		verify := func(t *testing.T, good bool, change func([]inode, []u.Observation)) {
			t.Helper()
			s, a := reset()
			a.images[spaceImage{0, 15}] = true
			s.d.groups[0].extents = []region{{24, 32}, {64, 70}, {80, 82}}
			h := []inode{end, empty, prefix, makeFile()}
			h[2].body = bytes.Clone(h[2].body)
			events := []u.Observation{home, first, mid, last}
			change(h, events)
			a.idx = build(events...)
			s.hist[rr.number] = h
			o, ok, e := s.releasedObject(ctx, rr)
			if e != nil || ok != good {
				t.Fatalf("delivery=%v, error %v", ok, e)
			}
			if good {
				if len(o.Runs) != 3 || !o.RequirePartial || o.Status != f.Historical {
					t.Fatal(o)
				}
				for i, physical := range []int64{80 * b, 64 * b, 66 * b} {
					if o.Runs[i].Physical != physical {
						t.Fatal(i, o.Runs[i])
					}
				}
			}
		}
		verify(t, true, func([]inode, []u.Observation) {})
		verify(t, true, func(_ []inode, events []u.Observation) { events[2].At.Order = 30; events[3].At.Order = 30 })
		cases := map[string]func([]inode, []u.Observation){
			"still mapped":      func(_ []inode, x []u.Observation) { x[2].At.Order = 15 },
			"later tail":        func(_ []inode, x []u.Observation) { x[3].At.Order = 30 },
			"unwitnessed":       func(_ []inode, x []u.Observation) { x[2].At.Order = 19 },
			"short final":       func(_ []inode, x []u.Observation) { x[3].Length = b },
			"middle missing":    func(_ []inode, x []u.Observation) { x[2].Offset += b },
			"duplicate first":   func(_ []inode, x []u.Observation) { x[2] = first },
			"prefix relocated":  func(h []inode, _ []u.Observation) { h[2].body[10] ^= 1 },
			"same-count prefix": func(h []inode, _ []u.Observation) { h[2].body = h[3].body; h[2].count = 3 },
			"growing prefix": func(h []inode, _ []u.Observation) {
				h[1].body = h[2].body
				h[1].count = 2
				h[2].body = h[2].body[:16]
				h[2].count = 1
			},
			"physical overlap":  func(h []inode, _ []u.Observation) { be.PutUint64(h[3].body[40:], 81<<21|2) },
			"logical gap":       func(h []inode, _ []u.Observation) { be.PutUint64(h[3].body[32:], 4<<9) },
			"logical collision": func(h []inode, _ []u.Observation) { be.PutUint64(h[3].body[32:], 2<<9) },
			"unwritten":         func(h []inode, _ []u.Observation) { h[3].body[32] |= 0x80 },
			"past end":          func(h []inode, _ []u.Observation) { h[3].size = 4 * b },
			"short fork":        func(h []inode, _ []u.Observation) { h[3].size = 5*b + 1 },
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) { verify(t, false, mutate) })
		}
	})
}
