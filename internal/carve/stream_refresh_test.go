package carve_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// Poison each borrowed piece when its callback returns. A streaming
// search must not retain a source buffer or reread a previous region.
type borrowedRefresh struct {
	content.View
	calls int
	fail  error
}

func (v *borrowedRefresh) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	v.calls++
	if v.calls != 1 || w != v.Descriptor().Read {
		return c.ErrGrant
	}
	err := v.View.Read(ctx, w, func(p content.Piece) error {
		err := emit(p)
		for i := range p.Bytes {
			p.Bytes[i] = 0xee
		}
		return err
	})
	if err != nil {
		return err
	}
	return v.fail
}

func tableForStream(t *testing.T, v content.View) []byte {
	t.Helper()
	w := v.Descriptor().Read
	b, err := carve.NewRegionBuilder(w)
	if err != nil {
		t.Fatal(err)
	}
	if err = v.Read(t.Context(), w, b.Add); err != nil {
		t.Fatal(err)
	}
	sums, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return sums
}

func assertStreamingMarkers(t *testing.T, a, b carve.Markers) {
	t.Helper()
	if !slices.Equal(a.Gaps, b.Gaps) || len(a.Groups) != len(b.Groups) {
		t.Fatal(a, b)
	}
	for i, g := range a.Groups {
		h := b.Groups[i]
		if g.Name != h.Name || !slices.Equal(g.Headers, h.Headers) || !slices.Equal(g.Footers, h.Footers) || len(g.Runs)+len(h.Runs) != 0 {
			t.Fatal(g, h)
		}
	}
}

func TestRefreshStreamOnePass(t *testing.T) {
	const off = 37
	const width = carve.BatchBytes
	const boundary = off + width
	var called atomic.Int64
	ds := []driver.Driver{
		{Name: "one", Header: "ABC", Alternatives: []string{"XYZ"}, Offset: 21, ProbeSize: 256, ProbeMin: 4, Footer: "end",
			Accept: func(p []byte) bool { called.Add(1); return p[3] == '!' && (len(p) < 256 || p[255] != '*') }},
		{Name: "two", Header: "hdr", Footer: "stop"},
	}
	for _, tail := range []int64{1, 254, 255, 256, 8193} {
		w := c.Span{Offset: off, Length: 2*width + tail}
		data := make([]byte, w.End()+8)
		for at, s := range map[int]string{
			off - 1: "ABC!", off + 70: "hdr", boundary - 125: "XYZ!", boundary - 2: "stop",
			boundary + 311: "ABC!", boundary + width - 12: "ABC!",
		} {
			copy(data[at:], s)
		}
		copy(data[w.End()-4:], "ABC!end")
		q := c.Request{Read: w, TrackBatches: true, ScanWithHash: true, ScanWorkers: 3, Budget: c.Budget{Candidates: 64}}
		mk := func(b []byte, gaps []c.Span, chunk int64) content.View { return shardView(t, b, w, gaps, chunk) }
		src := mk(data, nil, 1<<20)
		base := tableForStream(t, src)
		var old carve.Markers
		if err := old.Extend(t.Context(), src, w, 256, q, ds...); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name   string
			chunk  int64
			gaps   []c.Span
			change int
			want   byte
		}{
			{"same", 65533, nil, 0, 7},
			{"body", width + 127, nil, boundary + 255, 5},
			{"lookahead", width * 3, nil, boundary + 130, 4},
			{"hole", 199933, []c.Span{{Offset: boundary - 23, Length: 70}}, 0, 4},
			{"last byte", width, nil, int(w.End() - 1), map[bool]byte{true: 1, false: 3}[tail <= 255]},
			{"all lost", 1 << 20, []c.Span{w}, 0, 0},
		} {
			now := bytes.Clone(data)
			if tc.change != 0 {
				now[tc.change] = '*'
			}
			view := mk(now, tc.gaps, tc.chunk)
			var full carve.Markers
			if e := full.Extend(t.Context(), view, w, 256, q, ds...); e != nil {
				t.Fatal(e)
			}
			r, e := carve.PrepareRefresh(w, old, ds, base)
			if e != nil {
				t.Fatal(e)
			}
			b, e := carve.NewRegionBuilder(w)
			if e != nil {
				t.Fatal(e)
			}
			spy := &borrowedRefresh{View: view}
			called.Store(0)
			got, e := r.Stream(t.Context(), spy, b, q, ds, func(content.Piece) error { return nil })
			if e != nil || spy.calls != 1 || !bytes.Equal(r.Mask(), []byte{tc.want}) {
				t.Fatalf("%s tail %d mask %x reads %d: %v", tc.name, tail, r.Mask(), spy.calls, e)
			}
			if tc.name == "same" && called.Load() != 0 {
				t.Fatal("redundant signature probes")
			}
			if tc.name == "body" && called.Load() == 0 {
				t.Fatal("skipped changed region")
			}
			assertStreamingMarkers(t, got, full)
			sums, e := b.Finish()
			if e != nil || !bytes.Equal(sums, tableForStream(t, mk(now, tc.gaps, 77777))) {
				t.Fatal(tc.name, e)
			}
			if e := r.Confirm(got, w.End(), tc.gaps, ds); e != nil {
				t.Fatal(tc.name, e)
			}
		}
	}
}

func TestRefreshStreamFailures(t *testing.T) {
	const width = carve.BatchBytes
	raw := make([]byte, width*2+1024)
	copy(raw, "abcabcabcabcabcabc")
	w := c.Span{Length: int64(len(raw))}
	src := func() content.View { return shardView(t, raw, w, nil, 164021) }
	base := tableForStream(t, src())
	q := c.Request{Read: w, TrackBatches: true, ScanWithHash: true, Budget: c.Budget{Candidates: 1}}
	ds := []driver.Driver{{Name: "file", Header: "abc"}}
	var old carve.Markers
	if e := old.Extend(t.Context(), src(), w, 64, q, ds...); e != nil {
		t.Fatal(e)
	}
	for _, change := range []bool{false, true} {
		current := bytes.Clone(base)
		if change {
			current[0] ^= 1
		}
		for _, kind := range []string{"limit", "cancel", "error", "observer", "shards", "outside"} {
			r, e := carve.PrepareRefresh(w, old, ds, current)
			if e != nil {
				t.Fatal(e)
			}
			b, e := carve.NewRegionBuilder(w)
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithCancel(t.Context())
			next := q
			v := &borrowedRefresh{View: src()}
			bad := errors.New("source interrupted")
			if kind == "error" {
				v.fail = bad
			}
			if kind == "shards" {
				next.ScanShards = 2
			}
			if kind == "outside" {
				next.Read.Length--
			}
			var read int64
			got, err := r.Stream(ctx, v, b, next, ds, func(p content.Piece) error {
				read += p.Length
				if kind == "observer" && read > width+512 {
					return bad
				}
				if kind == "cancel" && read > width+512 {
					cancel()
				}
				return nil
			})
			cancel()
			if !bytes.Equal(r.Mask(), []byte{0}) || got.Count() != 0 || len(got.Groups) > 0 || len(got.Gaps) > 0 {
				t.Fatal("partial search escaped")
			}
			switch kind {
			case "limit":
				if !carve.MarkerLimit(err) || read != w.Length {
					t.Fatal(change, kind, err, read)
				}
				if sums, e := b.Finish(); e != nil || !bytes.Equal(sums, base) {
					t.Fatal(e)
				}
			case "error", "observer":
				if !errors.Is(err, bad) {
					t.Fatal(kind, err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case "shards", "outside":
				if v.calls != 0 || !errors.Is(err, c.ErrGrant) {
					t.Fatal(err)
				}
			default:
				t.Fatal(kind)
			}
		}
	}
}
