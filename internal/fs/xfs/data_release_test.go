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
	t.Run("deferred chunk", func(t *testing.T) {
		for _, test := range []struct {
			name  string
			ok    bool
			items []u.Observation
		}{
			{"exact", true, []u.Observation{event(24, 8, u.Released, 42), data}},
			{"no release", false, []u.Observation{data}},
			{"wrong commit", false, []u.Observation{event(24, 8, u.Released, 41), data}},
			{"partial", false, []u.Observation{event(24, 7, u.Released, 42), data}},
			{"reused", false, []u.Observation{event(24, 8, u.Released, 42), data, event(25, 1, u.Claimed, 47)}},
			{"two releases", false, []u.Observation{home, event(24, 8, u.Released, 42), data}},
			{"wrong file release", false, []u.Observation{event(24, 8, u.Released, 42), event(64, 2, u.Released, 42)}},
		} {
			s, a := reset()
			s.d.releases.complete = true
			s.d.logHead = 61
			a.images[spaceImage{0, 42}] = true
			a.deferred.observe(s.d, logRecord{lsn: 42, freeItems: [][]byte{testFreeItem(extentFreeDone, 7, 24, 8)}})
			a.deferred.observe(s.d, logRecord{lsn: 40, freeItems: [][]byte{testFreeItem(extentFreeIntent, 7, 24, 8)}})
			a.idx = build(test.items...)
			stamps, e := s.checkDataRelease(ctx, rr, old, track)
			if test.ok {
				if e != nil || len(stamps) != 1 || stamps[0] != 30 {
					t.Fatal(test.name, stamps, e)
				}
			} else if !errors.Is(e, f.ErrGap) {
				t.Fatal(test.name, stamps, e)
			}
		}
	})
	t.Run("shared free proof", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			valid bool
			extra []u.Observation
		}{
			{"complete", true, []u.Observation{event(72, 18, u.Released, 52)}},
			{"missing", false, nil},
			{"partial", false, []u.Observation{event(73, 17, u.Released, 52)}},
			{"wrong transaction", false, []u.Observation{event(72, 18, u.Released, 50)}},
			{"contradiction", false, []u.Observation{event(72, 18, u.Released, 52), event(73, 1, u.Claimed, 53)}},
			{"metadata", false, []u.Observation{event(72, 18, u.Released, 52), {Kind: u.Reserved, Span: f.Span{Offset: 89 * b, Length: b}, Source: "metadata", Confirmed: true}}},
		} {
			s, a := reset()
			s.d.releases.complete = true
			s.d.logHead = 61
			s.d.groups[0].extents = append(s.d.groups[0].extents, region{72, 90})
			a.images[spaceImage{0, 42}] = true
			a.images[spaceImage{0, 52}] = true
			a.deferred.observe(s.d, logRecord{lsn: 52, freeItems: [][]byte{testFreeItem(extentFreeDone, 8, 72, 18)}})
			a.deferred.observe(s.d, logRecord{lsn: 42, freeItems: [][]byte{testFreeItem(extentFreeDone, 7, 24, 8), testFreeItem(extentFreeIntent, 8, 72, 18)}})
			a.deferred.observe(s.d, logRecord{lsn: 40, freeItems: [][]byte{testFreeItem(extentFreeIntent, 7, 24, 8)}})
			a.idx = build(append([]u.Observation{event(24, 8, u.Released, 42), data}, tc.extra...)...)
			stamps, err := s.checkDataRelease(ctx, rr, old, track)
			if tc.valid {
				if err != nil || len(stamps) != 1 || stamps[0] != 30 {
					t.Fatal(tc.name, stamps, err)
				}
			} else if !errors.Is(err, f.ErrGap) {
				t.Fatal(tc.name, stamps, err)
			}
		}
	})
	t.Run("later allocation", func(t *testing.T) {
		// The chunk exists at 10. The first linked mapping appears at 14.
		// Exercise both a populated inode with no earlier image and the
		// same mapping following an explicitly linked empty file.
		full := old
		full.lsn, full.forkBlocks = 14, 2
		init := old
		init.size, init.count, init.body = 0, 0, nil
		allocation := event(64, 2, u.Claimed, 14)
		makeCase := func(h []inode, items ...u.Observation) (*scanner, *dataRelease) {
			t.Helper()
			s, a := reset()
			s.hist[rr.number] = h
			a.images[spaceImage{0, 14}] = true
			a.idx = build(items...)
			index, err := s.claims(ctx)
			if err != nil {
				t.Fatal(err)
			}
			s.usage = index
			return s, a
		}
		withInit := []inode{end, empty, full, init}
		for _, h := range [][]inode{withInit, withInit[:3]} {
			for i, changes := range [][]u.Observation{
				{home, data, allocation},
				{home, data, event(63, 4, u.Claimed, 14)},
			} {
				s, _ := makeCase(h, changes...)
				o, ok, err := s.releasedObject(ctx, rr)
				if !ok || err != nil || o.Status != f.Historical || !o.RequirePartial || len(o.Runs) != 1 || o.Runs[0].Physical != 64*b || o.Runs[0].Length != b+79 || o.Evidence[len(o.Evidence)-1].Check != "XFS staged allocation" {
					t.Fatal(i, o, ok, err)
				}
			}
		}
		for name, changes := range map[string][]u.Observation{
			"no claim": {home, data}, "early": {home, data, event(64, 2, u.Claimed, 10)},
			"wrong transaction":   {home, data, event(64, 2, u.Claimed, 15)},
			"prefix":              {home, data, event(64, 1, u.Claimed, 14)},
			"duplicate":           {home, data, allocation, allocation},
			"two changes":         {home, data, allocation, event(65, 1, u.Claimed, 11)},
			"intervening release": {home, data, allocation, event(65, 1, u.Released, 13)},
			"last byte reserved":  {home, data, allocation, {Kind: u.Reserved, Span: f.Span{Offset: 66*b - 1, Length: 1}, Source: "log", Confirmed: true}},
			"later reuse":         {home, data, allocation, event(65, 1, u.Claimed, 31)},
			"no chunk retirement": {data, allocation},
			"no data retirement":  {home, allocation},
			"unknown":             {home, data, allocation, {Kind: u.HistoryGap, Span: data.Span, Source: "gap"}},
		} {
			s, _ := makeCase(withInit, changes...)
			if _, ok, err := s.releasedObject(ctx, rr); ok || err != nil {
				t.Fatal(name, ok, err)
			}
		}
		for i, edit := range []func([]inode, *dataRelease){
			func(h []inode, _ *dataRelease) { h[3].lsn = 9 },
			func(h []inode, _ *dataRelease) { h[3].gen++ },
			func(h []inode, _ *dataRelease) { h[3].birth++ },
			func(h []inode, _ *dataRelease) { h[3].size++ },
			func(h []inode, _ *dataRelease) { h[3].forkBlocks++ },
			func(h []inode, _ *dataRelease) { h[3].body = []byte{1} },
			func(h []inode, _ *dataRelease) { h[3].links = 0 },
			func(h []inode, _ *dataRelease) { h[3].releaseMapped = false },
			func(h []inode, _ *dataRelease) { h[2].forkBlocks-- },
			func(h []inode, _ *dataRelease) { h[2].lsn = 9 },
			func(h []inode, _ *dataRelease) { h[1].lsn = 14 },
			func(h []inode, _ *dataRelease) { h[2].links = 2 },
			func(_ []inode, a *dataRelease) { delete(a.images, spaceImage{0, 14}) },
		} {
			h := append([]inode(nil), withInit...)
			s, a := makeCase(h, home, data, allocation)
			edit(h, a)
			if _, ok, err := s.releasedObject(ctx, rr); ok || err != nil {
				t.Fatal(i, ok, err)
			}
		}
		t.Run("multiple preallocation transactions", func(t *testing.T) {
			written := full
			written.lsn, written.count, written.forkBlocks, written.size = 17, 2, 3, 2*b+79
			written.body = make([]byte, 32)
			be.PutUint64(written.body[8:], 64<<21|2)
			be.PutUint64(written.body[16:], 2<<9)
			be.PutUint64(written.body[24:], 72<<21|1)
			last := written
			last.lsn, last.body = 16, bytes.Clone(written.body)
			last.body[0], last.body[16] = 128, 128
			early := last
			early.lsn, early.count, early.size, early.forkBlocks, early.body = 14, 1, 2*b, 2, bytes.Clone(last.body[:16])
			row := []inode{end, empty, written, last, early, init}
			second := event(72, 1, u.Claimed, 16)
			marker := func(x inode, s f.Span) u.Observation {
				return u.Observation{Span: s, Kind: u.Reserved, Source: "XFS unwritten extent", Confirmed: true, Owner: preallocation(x, x.lsn, s)}
			}
			events := []u.Observation{home, data, event(72, 1, u.Released, 30), allocation, second, marker(early, data.Span), marker(last, data.Span), marker(last, second.Span)}
			try := func(want bool, h []inode, changes []u.Observation) {
				t.Helper()
				s, a := makeCase(h, changes...)
				a.images[spaceImage{0, 16}] = true
				s.d.groups[0].extents = append(s.d.groups[0].extents, region{72, 73})
				obj, got, err := s.releasedObject(ctx, rr)
				if err != nil || got != want {
					t.Fatalf("wanted %v, got %v: %v", want, got, err)
				}
				if got && (obj.Status != f.Historical || !obj.RequirePartial || len(obj.Runs) != 2 || obj.Runs[0].Physical != 64*b || obj.Runs[1].Physical != 72*b || obj.Runs[1].Length != 79) {
					t.Fatal(obj)
				}
			}
			try(true, row, events)
			try(true, row[:5], events)
			for i := range events {
				other := append([]u.Observation(nil), events[:i]...)
				try(false, row, append(other, events[i+1:]...))
			}
			for i := 3; i < len(events); i++ {
				other := append([]u.Observation(nil), events...)
				try(false, row, append(other, events[i]))
			}

			// Identical snapshots at different LSNs are distinct evidence. Neither
			// substitutes for the other or authorizes a second claim.
			again := last
			again.lsn = 17
			later := written
			later.lsn = 18
			repeated := []inode{end, empty, later, again, last, early, init}
			plus := append(append([]u.Observation(nil), events...), marker(again, data.Span), marker(again, second.Span))
			try(true, repeated, plus)
			try(false, repeated, plus[:len(plus)-1])
			try(false, repeated, append(plus, event(72, 1, u.Claimed, 17)))
			try(false, repeated, append(plus, event(64, 1, u.Released, 15)))
			try(false, repeated, append(plus, u.Observation{Span: second.Span, Source: "metadata", Kind: u.Reserved, Confirmed: true}))
			// Repositioning, shortening, wrong identities and mixed write states
			// must never be normalized into a complete reservation.
			for _, change := range []func(*inode){
				func(x *inode) { x.body[24] ^= 1 }, func(x *inode) { x.body[16] &= 127 },
				func(x *inode) { x.size-- }, func(x *inode) { x.lsn-- }, func(x *inode) { x.gen++ },
				func(x *inode) { x.birth++ }, func(x *inode) { x.number++ }, func(x *inode) { x.coreOnly = true },
				func(x *inode) { x.releaseMapped = false }, func(x *inode) { x.forkBlocks-- }, func(x *inode) { x.attributeCount++ },
			} {
				copyRow := append([]inode(nil), repeated...)
				copyRow[3].body = bytes.Clone(again.body)
				change(&copyRow[3])
				try(false, copyRow, plus)
			}
			for _, change := range []func(*inode){
				func(x *inode) { x.size-- }, func(x *inode) { x.body[14]++ }, func(x *inode) { x.body = x.body[:15] },
				func(x *inode) { x.forkBlocks-- }, func(x *inode) { x.body[0] = 0 }, func(x *inode) { x.links = 0 },
			} {
				copyRow := append([]inode(nil), row...)
				copyRow[4].body = bytes.Clone(early.body)
				change(&copyRow[4])
				try(false, copyRow, events)
			}
			for i := 5; i < len(events); i++ {
				other := append([]u.Observation(nil), events...)
				other[i].Owner += "/other"
				try(false, row, other)
			}
		})
		t.Run("preallocation conversion", func(t *testing.T) {
			written := full
			written.lsn = 16
			reserve := full
			reserve.body = bytes.Clone(full.body)
			reserve.body[0] = 0x80
			start := init
			start.lsn = 12
			h := []inode{end, empty, written, reserve, start}
			key := preallocation(reserve, reserve.lsn, data.Span)
			marker := u.Observation{Span: data.Span, Kind: u.Reserved, Source: "XFS unwritten extent", Confirmed: true, Owner: key}
			try := func(row []inode, ok bool, changes ...u.Observation) {
				t.Helper()
				s, _ := makeCase(row, changes...)
				obj, got, err := s.releasedObject(ctx, rr)
				if err != nil || got != ok || got && (len(obj.Runs) != 1 || obj.Runs[0].State != f.Data || obj.Runs[0].Physical != 64*b || obj.Status != f.Historical || !obj.RequirePartial) {
					t.Fatal(obj, got, ok, err)
				}
			}
			try(h, true, home, data, allocation, marker)
			try(h[:4], true, home, data, allocation, marker)
			same := reserve
			same.lsn = rr.created
			sameRow := []inode{end, empty, written, same}
			exact := marker
			exact.Owner = preallocation(same, same.lsn, data.Span)
			immediate := event(64, 2, u.Claimed, rr.created)
			try(sameRow, true, home, data, immediate, exact)
			try(sameRow, false, home, data, exact)
			try(sameRow, false, home, data, allocation, exact)
			try(sameRow, false, home, data, immediate, marker)
			try(h, false, home, data, allocation)
			try(h, false, home, data, marker)
			try(h, false, home, data, allocation, marker, marker)
			try(h, false, home, data, allocation, marker, event(65, 1, u.Released, 15))
			try(h, false, home, data, allocation, marker, event(65, 1, u.Claimed, 16))
			try(h, false, home, data, allocation, marker, u.Observation{Span: data.Span, Kind: u.Reserved, Source: "metadata", Confirmed: true})
			try(withInit, false, home, data, allocation, marker)
			for _, edit := range []func(*u.Observation){
				func(m *u.Observation) { m.Owner += "x" },
				func(m *u.Observation) { m.Source = "metadata" },
				func(m *u.Observation) { m.Length-- },
				func(m *u.Observation) { m.Confirmed = false },
			} {
				other := marker
				edit(&other)
				try(h, false, home, data, allocation, other)
			}
			for _, edit := range []func([]inode){
				func(row []inode) { row[3].body[0] = 0 },
				func(row []inode) { row[3].body[14] ^= 1 },
				func(row []inode) { row[2].body[0] = 128 },
				func(row []inode) { row[2].body = row[2].body[:15] },
				func(row []inode) { row[2].lsn = 14 },
				func(row []inode) { row[2].size-- },
				func(row []inode) { row[3].links = 2 },
				func(row []inode) { row[3].gen++ },
				func(row []inode) { row[3].forkBlocks++ },
				func(row []inode) { row[4].birth++ },
			} {
				row := append([]inode(nil), h...)
				row[2].body = bytes.Clone(row[2].body)
				row[3].body = bytes.Clone(row[3].body)
				edit(row)
				try(row, false, home, data, allocation, marker)
			}
		})
		s, a := makeCase(withInit, home, data, allocation)
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		if e := a.assigned(stopped, s.d, data.Span, 10, 14); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	})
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
