package carve

import (
	"bytes"
	"compress/gzip"
	"math"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/testkit"
)

// The marker index covers the whole grant. Only checker reads are measured
// here, after discovery and without the file identity or export phases.
type cappedRead struct {
	t      *testing.T
	r      *bytes.Reader
	lo, hi int64
	calls  int
}

func (r *cappedRead) ReadAt(p []byte, off int64) (int, error) {
	r.t.Helper()
	if off < r.lo || off > r.hi || int64(len(p)) > r.hi-off {
		r.t.Fatalf("read %d+%d outside [%d,%d)", off, len(p), r.lo, r.hi)
	}
	r.calls++
	return r.r.ReadAt(p, off)
}

func TestWindowCheckerReads(t *testing.T) {
	var buf bytes.Buffer
	gz, e := gzip.NewWriterLevel(&buf, gzip.NoCompression)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = gz.Write(make([]byte, 5600)); e != nil {
		t.Fatal(e)
	}
	if e = gz.Close(); e != nil {
		t.Fatal(e)
	}
	const skip = 117
	for _, name := range []string{"gzip", "lucene"} {
		for _, n := range []int64{1, 16} {
			t.Run(name, func(t *testing.T) {
				data := buf.Bytes()
				g := Group{Name: name, Headers: []int64{skip}}
				f := &c.CarveFilter{BlockSize: 512}
				if name == "gzip" {
					f.MaxStreamBlocks = n
				} else {
					data = testkit.Envelope(4272)
					g.Footers = []int64{skip + int64(len(data)) - 16}
					f.MaxFooterSearchBlocks = n
				}
				raw := append(make([]byte, skip), data...)
				raw = append(raw, make([]byte, 9000)...)
				span := c.Span{Length: int64(len(raw))}
				r := &cappedRead{t: t, r: bytes.NewReader(raw), lo: skip, hi: skip + n*512}
				v, e := content.NewSource(r, "image", c.ViewDescriptor{ID: "v", Read: span}, nil, 167, 0)
				if e != nil {
					t.Fatal(e)
				}
				q := c.Request{Read: span, MaxRecord: span.Length, MaxExpanded: 1 << 20, Budget: c.Budget{Candidates: 6}, CarveFilter: f}
				drivers, e := driver.Select([]string{name})
				if e != nil {
					t.Fatal(e)
				}
				got, start, hits, e := NewEvaluator(v, q, drivers, Markers{Groups: []Group{g}}).Check(t.Context(), 0)
				if e != nil || got != name || start != skip || len(hits) == 0 {
					t.Fatalf("%s %d %+v %v", got, start, hits, e)
				}
				if n == 16 && (r.calls == 0 || len(hits) != 1 || !hits[0].Bounded() || hits[0].End != skip+int64(len(data))) {
					t.Fatalf("full %+v", hits)
				}
				if n == 1 {
					for _, h := range hits {
						if h.Bounded() {
							t.Fatalf("promoted truncated result %+v", h)
						}
					}
				}
			})
		}
	}
}

func FuzzWindowUnseen(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 126, 127, 128, 129, 253, 254, 255}, uint8(127), uint8(122), uint8(6), false)
	f.Add([]byte{0, 0, 1, 8, 9, 11, 255}, uint8(254), uint8(1), uint8(16), true)
	f.Fuzz(func(t *testing.T, raw []byte, n, cap, footer uint8, high bool) {
		if len(raw) > 256 {
			return
		}
		base := int64(0)
		if high {
			base = math.MaxInt64 - 260
		}
		start := base + 4
		last := start + 1 + int64(n)
		limit, tail := int64(cap)+1, int64(footer)+1
		ends := []int64{start - 1, start, last - 1, last}
		for _, b := range raw {
			ends = append(ends, base+int64(b))
		}
		slices.Sort(ends)
		ends = slices.Compact(ends)
		lo, hi := unseen(ends, start, last, limit, tail)
		if lo < 0 || hi < lo || hi > len(ends) {
			t.Fatalf("interval [%d,%d)", lo, hi)
		}
		for i, off := range ends {
			want := off >= start && last-off >= tail && off-start+tail > limit
			if (i >= lo && i < hi) != want {
				t.Fatalf("interval [%d,%d) at %d start %d last %d cap %d tail %d", lo, hi, off, start, last, limit, tail)
			}
		}
	})
}
