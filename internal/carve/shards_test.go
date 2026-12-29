package carve_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

type parallelReads struct {
	content.View
	mu    sync.Mutex
	spans []c.Span
	ready chan struct{}
	count int
}

// No Read completes until all expected readers are inside the view.
// Actual concurrent entry is a correctness requirement, independent of timing.
func (r *parallelReads) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	r.mu.Lock()
	r.spans = append(r.spans, w)
	if len(r.spans) == r.count {
		close(r.ready)
	}
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.ready:
	}
	return r.View.Read(ctx, w, emit)
}

func shardView(t *testing.T, data []byte, b c.Span, gaps []c.Span, chunk int64) *content.Source {
	t.Helper()
	v, err := content.NewSource(bytes.NewReader(data), "source", c.ViewDescriptor{ID: "v", Read: b}, gaps, chunk, 0)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestShardedSearchCoverage(t *testing.T) {
	const start = 43
	const width = 128 << 10
	d := driver.Driver{Name: "cross", Header: "HDR", Alternatives: []string{"ALT"}, Offset: 11, ProbeSize: 256, ProbeMin: 4, Accept: func(b []byte) bool { return b[3] == '!' && (len(b) < 256 || b[255] != '*') }}
	f := driver.Driver{Name: "second", Header: "xx", Footer: "FOOT!"}
	for _, shards := range []int{2, 3, 4, 7, 8} {
		// Non-divisible, offset window with a short tail beyond this batch.
		w := c.Span{Offset: start, Length: int64(shards*width + 1)}
		bound := c.Span{Offset: start, Length: w.Length + 103}
		raw := make([]byte, bound.End())
		var expected, seconds, ends []int64
		var gaps []c.Span
		copy(raw[start:], "HDR!")
		for i := 1; i < shards; i++ {
			off := int64(start + 1 + i*width)
			copy(raw[off-256:], "ALT!")
			expected = append(expected, off-256-d.Offset)
			copy(raw[off-2:], "HDR!")
			copy(raw[off+4:], "xx")
			seconds = append(seconds, off+4)
			copy(raw[off+12:], "FOOT!")
			ends = append(ends, off+12)
			switch i % 4 {
			case 0:
				// An unobserved byte splits the literal.
				gaps = append(gaps, c.Span{Offset: off - 1, Length: 2})
			case 1:
				// A real gap shortens a variable probe.
				gaps = append(gaps, c.Span{Offset: off + 17, Length: 7})
				expected = append(expected, off-2-d.Offset)
			case 2:
				// Reject only with the very last byte of the full probe.
				raw[off+253] = '*'
			case 3:
				expected = append(expected, off-2-d.Offset)
			}
		}
		copy(raw[w.End()-3:], "FOOT!")
		ends = append(ends, w.End()-3)
		copy(raw[w.End()+9:], "ALT!xx")
		var missing int64
		for _, g := range gaps {
			missing += g.Length
		}
		exact := len(expected) + len(seconds) + len(ends)
		for _, chunk := range []int64{317, 65535, 1 << 20} {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			v := shardView(t, raw, bound, gaps, chunk)
			r := &parallelReads{View: v, ready: make(chan struct{}), count: shards}
			var got carve.Markers
			err := got.Extend(ctx, r, w, exact, c.Request{Read: bound, ScanShards: shards, ScanWorkers: 16}, d, f)
			cancel()
			if err != nil || len(r.spans) != shards || len(got.Groups) != 2 || !slices.Equal(got.Groups[0].Headers, expected) || !slices.Equal(got.Groups[1].Headers, seconds) || !slices.Equal(got.Groups[1].Footers, ends) || !slices.Equal(got.Gaps, gaps) || got.Count() != exact || v.ReadBytes() != bound.Length-missing {
				t.Fatalf("parts=%d chunk=%d markers=%+v want=%v %v %v gaps=%v reads=%v bytes=%d err=%v", shards, chunk, got, expected, seconds, ends, gaps, r.spans, v.ReadBytes(), err)
			}
			slices.SortFunc(r.spans, func(a, b c.Span) int { return int(a.Offset - b.Offset) })
			next := w.Offset
			for _, s := range r.spans {
				if s.Offset != next || s.Length < 65536 {
					t.Fatal(r.spans)
				}
				next = s.End()
			}
			if next != bound.End() {
				t.Fatal(r.spans)
			}
			var want carve.Markers
			err = want.Extend(t.Context(), v, w, exact, c.Request{}, d, f)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal(err, got, want)
			}
		}
	}
}

func TestShardedSearchLimits(t *testing.T) {
	d := driver.Driver{Name: "dense", Header: "AA", Footer: "!_"}
	data := bytes.Repeat([]byte("AA!_"+string(make([]byte, 60))), 1<<14)
	w := c.Span{Length: int64(len(data))}
	v := shardView(t, data, w, nil, w.Length)
	var expected carve.Markers
	const total = 1 << 15
	if e := expected.Extend(t.Context(), v, w, total, c.Request{}, d); e != nil || expected.Count() != total {
		t.Fatal(e, expected.Count())
	}
	for _, n := range []int{2, 3, 8} {
		for _, workers := range []int{0, 16} {
			for _, limit := range []int{0, 1, total - 1, total, total + 1} {
				var m carve.Markers
				q := c.Request{ScanShards: n, ScanWorkers: workers}
				err := m.Extend(t.Context(), v, w, limit, q, d)
				if limit < total {
					if !carve.MarkerLimit(err) || len(m.Groups) != 0 || len(m.Gaps) != 0 {
						t.Fatalf("limit=%d count=%d err=%v", limit, m.Count(), err)
					}
				} else if err != nil || !reflect.DeepEqual(m, expected) {
					t.Fatal(n, limit, err, m.Count())
				}
			}
		}
	}
}

type brokenShard struct {
	content.View
	mode   int
	stop   func()
	active atomic.Int64
}

var lostPart = errors.New("failed shard")

func (v *brokenShard) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	v.active.Add(1)
	defer v.active.Add(-1)
	if w.End() == v.Descriptor().Read.End() {
		switch v.mode {
		case 0:
			return lostPart
		case 1:
			w.Length--
		case 2:
			w.Offset++
			w.Length--
		case 3:
			v.stop()
			return ctx.Err()
		case 4:
			return emit(content.Piece{Extent: c.Extent{Span: w, State: c.Inferred}, Bytes: bytes.Repeat([]byte{'A'}, int(w.Length))})
		}
	}
	return v.View.Read(ctx, w, emit)
}

func TestShardedSearchAbort(t *testing.T) {
	data := make([]byte, 1<<20)
	w := c.Span{Length: int64(len(data))}
	d := driver.Driver{Name: "test", Header: "ABC"}
	v := shardView(t, data, w, nil, 64<<10)
	for mode, want := range []error{lostPart, c.ErrCorrupt, c.ErrCorrupt, context.Canceled, c.ErrCorrupt} {
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		b := &brokenShard{View: v, mode: mode, stop: stop}
		marker := func() carve.Markers {
			return carve.Markers{Groups: []carve.Group{{Name: "test", Headers: []int64{1, 23}}}, Gaps: []c.Span{{Offset: 9, Length: 2}}}
		}
		m := marker()
		err := m.Extend(ctx, b, c.Span{Offset: 1024, Length: w.Length - 1024}, 50, c.Request{ScanShards: 8}, d)
		stop()
		if !errors.Is(err, want) || b.active.Load() != 0 || !reflect.DeepEqual(m, marker()) {
			t.Fatal(mode, err, b.active.Load(), m)
		}
	}
	before := v.ReadBytes()
	for _, n := range []int{-1, c.MaxScanShards + 1} {
		var m carve.Markers
		if e := m.Extend(t.Context(), v, w, 1, c.Request{ScanShards: n}, d); !errors.Is(e, c.ErrRange) {
			t.Fatal(e)
		}
	}
	if v.ReadBytes() != before {
		t.Fatal("invalid count read input")
	}
}

func TestShardedSearchReaderBounds(t *testing.T) {
	data := make([]byte, 1<<20)
	d := driver.Driver{Name: "only", Header: "MAGIC"}
	for _, tc := range []struct {
		n, readers int
		q          c.Request
	}{
		{131071, 1, c.Request{ScanShards: 8}},
		{131072, 2, c.Request{ScanShards: 8}},
		{len(data), 3, c.Request{ScanShards: 8, ScanWorkers: 3}},
		{len(data), 1, c.Request{ScanShards: 8, Budget: c.Budget{ReadBytes: 2 << 20}}},
		{len(data), 1, c.Request{ScanShards: 8, Budget: c.Budget{ScanSeconds: 30}}},
		{len(data), 1, c.Request{ScanShards: 8, ScanWithHash: true}},
		{len(data), 1, c.Request{ScanShards: 8, FromIndex: "key"}},
	} {
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		w := c.Span{Length: int64(tc.n)}
		v := shardView(t, data, w, nil, 4096)
		r := &parallelReads{View: v, count: 1, ready: make(chan struct{})}
		var m carve.Markers
		e := m.Extend(ctx, r, w, 9, tc.q, d)
		stop()
		if e != nil || len(r.spans) != tc.readers || v.ReadBytes() != w.Length {
			t.Fatal(e, r.spans, tc.readers, v.ReadBytes())
		}
	}
}

type badUnit struct {
	*bytes.Reader
	fault c.Span
}

func (r badUnit) ReadAt(dst []byte, off int64) (int, error) {
	if off < r.fault.End() && off+int64(len(dst)) > r.fault.Offset {
		return 0, errors.New("unreadable sector")
	}
	return r.Reader.ReadAt(dst, off)
}

func TestShardedSearchSectorLoss(t *testing.T) {
	const size = 1 << 20
	raw := make([]byte, size+67)
	view := c.Span{Offset: 37, Length: size + 19}
	loss := c.Span{Offset: size / 2, Length: 512}
	for _, at := range []int64{loss.Offset - 64, loss.Offset - 1, loss.Offset + 7, loss.End() - 2, loss.End() + 4} {
		copy(raw[at:], "HDR!")
	}
	d := driver.Driver{Name: "sectors", Header: "HDR", ProbeSize: 256, ProbeMin: 4, Accept: func(b []byte) bool { return b[3] == '!' }}
	for _, n := range []int{0, 2, 3, 4, 7, 8} {
		src, e := content.NewSource(badUnit{bytes.NewReader(raw), loss}, "source", c.ViewDescriptor{ID: "v", Read: view}, nil, 333337, 0)
		if e != nil {
			t.Fatal(e)
		}
		var m carve.Markers
		e = m.Extend(t.Context(), src, view, 2, c.Request{ScanShards: n, ScanWorkers: 8}, d)
		if e != nil || len(m.Groups) != 1 || !slices.Equal(m.Groups[0].Headers, []int64{loss.Offset - 64, loss.End() + 4}) || !slices.Equal(m.Gaps, []c.Span{loss}) || src.ReadBytes() != view.Length-loss.Length {
			t.Fatal(n, m, e, src.ReadBytes())
		}
	}
}
