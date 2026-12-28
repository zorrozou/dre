package carve_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

func pieces(t *testing.T, ctx context.Context, data []byte, view c.Span, gaps []c.Span, chunk, batch int64, workers, limit int, d driver.Driver) (carve.Markers, int64, error) {
	t.Helper()
	v, e := content.NewSource(bytes.NewReader(data), "source", c.ViewDescriptor{ID: "view", Read: view}, gaps, chunk, 0)
	if e != nil {
		t.Fatal(e)
	}
	q := c.Request{Read: view, ScanWorkers: workers, MaxRecord: 256 << 20}
	var m carve.Markers
	for off := view.Offset; off < view.End(); off += batch {
		w := c.Span{Offset: off, Length: min(view.End()-off, batch)}
		if e = m.Extend(ctx, v, w, limit-m.Count(), q, d); e != nil {
			break
		}
	}
	return m, v.ReadBytes(), e
}

// Independent expected positions, including a displaced literal, a footer,
// alternative headers, a missing span and the end of a short final probe.
func TestParallelProbeOwnership(t *testing.T) {
	const origin = 47
	const n = (1 << 20) + 37
	view := c.Span{Offset: origin, Length: n}
	d := driver.Driver{Name: "synthetic", Header: "SIG", Alternatives: []string{"ALT"}, Offset: 17, Footer: "END!", ProbeSize: 256, ProbeMin: 4, Accept: func(b []byte) bool { return b[3] == '#' }}
	for _, workers := range []int{2, 3, 4, 7, 16} {
		data := make([]byte, n+origin)
		var headers, footers []int64
		put := func(pos int, magic string) {
			copy(data[pos:], magic)
			headers = append(headers, int64(pos)-d.Offset)
			copy(data[pos+313:], "END!")
			footers = append(footers, int64(pos+313))
		}
		copy(data[origin:], "SIG#") // prior to allowed displacement
		put(origin+17, "ALT#")
		for i := 1; i < workers; i++ {
			at := origin + n*i/workers
			put(at-251, "SIG#")
			put(at-2, "ALT#")
			put(at+1+512, "SIG#")
		}
		copy(data[len(data)-4:], "ALT#")
		headers = append(headers, view.End()-4-d.Offset)
		slices.Sort(headers)
		slices.Sort(footers)
		for _, w := range []int{0, 1, workers} {
			got, read, e := pieces(t, t.Context(), data, view, nil, n, n, w, len(headers)+len(footers), d)
			if e != nil || read != n || len(got.Groups) != 1 || !slices.Equal(headers, got.Groups[0].Headers) || !slices.Equal(footers, got.Groups[0].Footers) {
				t.Fatalf("partition %d workers %d got %+v expected %v %v read %d err %v", workers, w, got, headers, footers, read, e)
			}
		}
		gaps := []c.Span{{Offset: int64(origin + n/workers - 1), Length: 2}, {Offset: origin + n - 6, Length: 1}}
		for _, cfg := range [][2]int64{{n, n}, {131077, 262144}, {300001, 524299}, {65535, 262144}} {
			a, ra, e := pieces(t, t.Context(), data, view, gaps, cfg[0], cfg[1], 0, 1000, d)
			b, rb, f := pieces(t, t.Context(), data, view, gaps, cfg[0], cfg[1], workers, 1000, d)
			if e != nil || f != nil || ra != rb || !reflect.DeepEqual(a, b) || !slices.Equal(gaps, b.Gaps) || slices.Contains(b.Groups[0].Headers, int64(origin+n/workers-2)-d.Offset) {
				t.Fatalf("gaps workers %d, %v: %v %v got %v %v read %d/%d", workers, cfg, e, f, a, b, ra, rb)
			}
		}
	}
}

func TestParallelMarkerBudget(t *testing.T) {
	data := bytes.Repeat([]byte("header__"), 1<<16)
	v := c.Span{Length: int64(len(data))}
	d := driver.Driver{Name: "synthetic", Header: "header"}
	const hits = 1 << 16
	for _, w := range []int{0, 1, 2, 5, 8, 16} {
		for _, limit := range []int{0, 1, 4096, hits - 1, hits} {
			m, _, e := pieces(t, t.Context(), data, v, nil, v.Length, v.Length, w, limit, d)
			if limit < hits {
				if !errors.Is(e, c.ErrBudget) || m.Count() != 0 || len(m.Groups) != 0 {
					t.Fatalf("published failed batch workers %d bound %d: %v", w, limit, e)
				}
			} else if e != nil || m.Headers() != hits || !slices.IsSorted(m.Groups[0].Headers) {
				t.Fatal(w, e)
			}
		}
	}
	for _, w := range []int{-1, c.MaxScanWorkers + 1} {
		if m, n, e := pieces(t, t.Context(), data, v, nil, v.Length, v.Length, w, hits, d); !errors.Is(e, c.ErrRange) || m.Count() != 0 || n != 0 {
			t.Fatalf("workers %d read %d: %v", w, n, e)
		}
	}
}

// Require four actual concurrent callbacks. Every worker must finish before
// the borrowed bytes return to the source, including when cancelled.
func TestParallelJoinOnCancellation(t *testing.T) {
	data := make([]byte, 4*65536)
	for i := 0; i < 4; i++ {
		copy(data[65536*i:], "test")
	}
	v := c.Span{Length: int64(len(data))}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var entered, exited atomic.Int32
	d := driver.Driver{Name: "synthetic", Header: "test", ProbeSize: 4, Accept: func(b []byte) bool {
		if entered.Add(1) == 4 {
			cancel()
		}
		<-ctx.Done()
		exited.Add(1)
		return true
	}}
	timer := time.AfterFunc(5*time.Second, cancel)
	defer timer.Stop()
	m, _, e := pieces(t, ctx, data, v, nil, v.Length, v.Length, 4, 4, d)
	if !errors.Is(e, context.Canceled) || entered.Load() != 4 || exited.Load() != 4 || m.Count() != 0 {
		t.Fatalf("entered %d exited %d records %d err %v", entered.Load(), exited.Load(), m.Count(), e)
	}
}

// Exercise uneven partitions, missing bytes and EOF. Use the public serial
// traversal as the equivalence oracle in addition to the known-position tests.
func FuzzParallelPieces(f *testing.F) {
	f.Add(uint8(2), uint16(65535), uint8(254), uint16(0), false)
	f.Add(uint8(5), uint16(1), uint8(1), uint16(65000), true)
	f.Fuzz(func(t *testing.T, degree uint8, shift uint16, width uint8, salt uint16, short bool) {
		workers := 2 + int(degree%5)
		n := workers * (65536 + int(salt)%811)
		view := c.Span{Offset: 19, Length: int64(n)}
		data := make([]byte, view.End())
		d := driver.Driver{Name: "probe", Header: "AB", Alternatives: []string{"CD"}, Offset: int64(shift % 128), Footer: "EF", ProbeSize: int(width) + 3, ProbeMin: 3,
			Accept: func(b []byte) bool { return len(b) > 2 && b[2] == '!' }}
		if d.ProbeSize > 256 {
			d.ProbeSize = 256
		}
		if d.ProbeSize <= d.ProbeMin {
			d.ProbeSize = 4
		}
		for i := 1; i < workers; i++ {
			off := 19 + n*i/workers - int(shift%513) + 128
			copy(data[off:], "AB!CD!EF")
		}
		copy(data[len(data)-3:], "CD!")
		var gaps []c.Span
		if short {
			gaps = []c.Span{{Offset: 19 + int64(n/workers) + int64(salt%256) - 128, Length: 1}}
		}
		a, na, e := pieces(t, t.Context(), data, view, gaps, int64(n), int64(n), 0, 512, d)
		b, nb, g := pieces(t, t.Context(), data, view, gaps, int64(n), int64(n), workers, 512, d)
		if e != nil || g != nil || na != nb || !reflect.DeepEqual(a, b) {
			t.Fatalf("read %d %d, err %v %v, %v %v", na, nb, e, g, a, b)
		}
	})
}
