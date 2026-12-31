package xfs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// The lab script supplies a fresh, isolated sparse-file fixture and the
// independent xfs_db output. No open device or write handle is accepted.
func TestV4FreeRangesDisk(t *testing.T) {
	dir := os.Getenv("DRE_V4_RANGE_SAMPLE")
	if dir == "" || os.Getenv("DRE_REMOTE_LAB") != "1" {
		t.Skip("optional kernel fixture")
	}
	source, e := os.Open(filepath.Join(dir, "image"))
	if e != nil {
		t.Fatal(e)
	}
	defer source.Close()
	info, e := source.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() != 387<<20 {
		t.Fatal("expected laboratory image")
	}
	var truth struct {
		Free     []f.Span
		Gap      int64
		Evidence string
	}
	b, e := os.ReadFile(filepath.Join(dir, "truth.json"))
	if e != nil || json.Unmarshal(b, &truth) != nil || len(truth.Free) != 37005 || truth.Gap <= 0 || len(truth.Evidence) != 64 {
		t.Fatal("truth", e)
	}
	d, e := (Driver{}).SelectMethods([]string{"v4-free"})
	if e != nil {
		t.Fatal(e)
	}
	g := d.(u.PartitionGuard)
	ctx := t.Context()
	total := info.Size()
	q := u.Query{Member: "data", Span: f.Span{Length: total}}
	collect := func(gaps []f.Span) *u.FreeRanges {
		v, e := f.ReaderView("data", "a", source, total, gaps)
		if e != nil {
			t.Fatal(e)
		}
		vol, e := f.NewVolume("lab", "v4", []f.Member{{ID: "data", Version: "a", Role: "data", Size: total, View: v}})
		if e != nil {
			t.Fatal(e)
		}
		p, e := d.Probe(ctx, vol)
		if e != nil {
			t.Fatal(e)
		}
		x, e := u.CollectFreeRanges(ctx, g, vol, p, q, 1<<24)
		if e != nil {
			t.Fatal(e)
		}
		return x
	}
	x := collect(nil)
	s := x.Stats()
	var rows []f.Span
	e = x.Walk(ctx, q.Span, func(w f.Span) error { rows = append(rows, w); return nil })
	if e != nil || !slices.Equal(rows, truth.Free) || s.UnknownBytes != 0 || s.EvidenceSHA256 != truth.Evidence {
		t.Fatal(s, e)
	}
	var n int64
	for i, w := range truth.Free {
		if i%37 == 0 || i == len(truth.Free)-1 {
			for _, k := range []int64{0, w.Length / 2, w.Length} {
				got, e := x.Before(w.Offset + k)
				if e != nil || got != n+k {
					t.Fatal(i, k, n, got, e)
				}
			}
		}
		n += w.Length
	}
	if n != s.FreeBytes {
		t.Fatal(n, s)
	}
	ptr := 0
	windows := 0
	for lo := int64(0); lo < total; lo += 131071 {
		hi := min(lo+131071, total)
		var expected, got []f.Span
		for ptr < len(rows) && rows[ptr].End() <= lo {
			ptr++
		}
		for j := ptr; j < len(rows) && rows[j].Offset < hi; j++ {
			a, b := max(lo, rows[j].Offset), min(hi, rows[j].End())
			expected = append(expected, f.Span{Offset: a, Length: b - a})
		}
		e = x.Walk(ctx, f.Span{Offset: lo, Length: hi - lo}, func(w f.Span) error { got = append(got, w); return nil })
		if e != nil || !slices.Equal(got, expected) {
			t.Fatal(lo, hi, e)
		}
		windows++
	}
	bad := collect([]f.Span{{Offset: truth.Gap, Length: 1}})
	if bad.Stats().FreeRuns != 0 || bad.Stats().UnknownBytes != total || bad.Stats().FreeBytes != 0 {
		t.Fatal(bad.Stats())
	}
	if e = bad.Walk(ctx, q.Span, func(f.Span) error { panic("incomplete ownership") }); e != nil {
		t.Fatal(e)
	}
	fmt.Println("V4 free range packed bytes", s.PackedBytes)
	fmt.Println("FC07a.4 disk", len(rows), n, windows, "unknown", bad.Stats().UnknownBytes)
}
