package carve

import (
	"bytes"
	"context"
	"fmt"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"slices"
	"testing"
)

type tinyRunMap struct {
	scanMap
	size int64
}

func (d tinyRunMap) Allocation(_ context.Context, _ f.Volume, _ f.Probe, q u.Query, emit func(u.Observation) error) error {
	for off := int64(0); off < q.Span.End(); off += d.size {
		k := u.Free
		if off/d.size%2 == 1 {
			k = u.Used
		}
		if e := emit(u.Observation{Span: f.Span{Offset: off, Length: d.size}, Kind: k, Source: "layout", Confirmed: true}); e != nil {
			return e
		}
	}
	return nil
}

// A reader that checks every request. The only expected overlaps are
// the two literal lookahead bytes at the start of a new scan batch.
type tinyReads struct {
	t                     testing.TB
	unit, at, halo, calls int64
}

func (r *tinyReads) ReadAt(b []byte, off int64) (int, error) {
	r.calls++
	n := int64(len(b))
	if off != r.at || cap(b) != len(b) || off%(2*r.unit) != 0 || n != r.unit && !(n == 2 && off > 0 && off%BatchBytes == 0) {
		r.t.Fatalf("unexpected range %d:%d after %d calls, want %d", off, n, r.calls, r.at)
	}
	clear(b)
	if n == 2 {
		r.halo++
	} else {
		if off/(r.unit*2)%8191 == 0 {
			copy(b[:3], "ABC")
			copy(b[len(b)-2:], "XY")
		}
		r.at += 2 * r.unit
	}
	return len(b), nil
}
func tinyScan(t testing.TB, count, unit int64) func() {
	t.Helper()
	span := c.Span{Length: count * unit * 2}
	view, e := f.ReaderView("reader", "v", bytes.NewReader(nil), span.Length, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("vol", "x", []f.Member{{ID: "data", Role: "data", View: view, Version: "v", Size: span.Length}})
	if e != nil {
		t.Fatal(e)
	}
	d := tinyRunMap{size: unit}
	ctx := t.Context()
	p, _ := d.Probe(ctx, v)
	x, e := u.CollectFreeRanges(ctx, d, v, p, u.Query{Span: span, Member: "data"}, int(count*2))
	if e != nil {
		t.Fatal(e)
	}
	if int64(x.Stats().FreeRuns) != count || x.Stats().FreeBytes != count*unit {
		t.Fatal(x.Stats())
	}
	var wantHeads, wantTails []int64
	for i := int64(0); i < count; i += 8191 {
		wantHeads = append(wantHeads, i*unit*2)
		wantTails = append(wantTails, i*unit*2+unit-2)
	}
	return func() {
		extra := (span.Length - 1) / BatchBytes
		total := count*unit + extra*2
		r := &tinyReads{t: t, unit: unit}
		meter, e := content.NewFragmentedJobMeter(total, nil)
		if e != nil {
			t.Fatal(e)
		}
		src, e := content.NewMeteredSource(r, "d", c.ViewDescriptor{ID: "input", Read: span}, nil, 1<<20, meter)
		if e != nil {
			t.Fatal(e)
		}
		var m Markers
		for off := int64(0); off < span.Length; off += BatchBytes {
			w := c.Span{Offset: off, Length: min(int64(BatchBytes), span.End()-off)}
			if e = m.ExtendFree(ctx, src, w, 2*len(wantHeads)-m.Count(), scanRequest, x, scanLiteral); e != nil {
				t.Fatal(e)
			}
		}
		if meter.ReadBytes() != total || meter.Denied() || r.at != span.Length || r.halo != extra || r.calls != count+extra ||
			len(m.Gaps) != 0 || len(m.Groups) != 1 || !slices.Equal(m.Groups[0].Headers, wantHeads) || !slices.Equal(m.Groups[0].Footers, wantTails) {
			t.Fatal("read mismatch", r, total, meter.ReadBytes(), m.Count())
		}
	}
}

func TestFreeScanShortReads(t *testing.T) {
	const n = 1250000
	tinyScan(t, n, 512)()
	tinyScan(t, 32769, 4096)()
	fmt.Println("IO01d scan", n, n*512, (n*1024-1)/BatchBytes, (n+8190)/8191, 32769)
}

// Only timed calls to the real marker scanner, excluding map creation.
// Data comes from a checked in-memory reader. No physical throughput
// or elapsed-time guarantee is inferred from this benchmark.
func BenchmarkFreeScanShortReads(b *testing.B) {
	for _, c := range []struct{ runs, size int64 }{{1250000, 512}, {131072, 4096}} {
		b.Run(fmt.Sprint(c.size), func(b *testing.B) {
			read := tinyScan(b, c.runs, c.size)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				read()
			}
		})
	}
}
