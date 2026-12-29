package dre

import (
	"context"
	"errors"
	"math"
	"strconv"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func deletedSample(key string, start, n int64) Candidate {
	return Candidate{ID: key, ViewID: "v", Driver: "ntfs", File: &Object{
		Key:    FileKey{Volume: "vol", Object: key, Generation: "1"},
		Status: f.Deleted, Size: n, Runs: []f.Run{{Member: "disk", Physical: start, State: f.Data, Span: Span{Length: n}}}}}
}

func TestDeletedOverlap(t *testing.T) {
	ctx := t.Context()
	// Adjacent, nested, chained and separate spans. Only the endpoints of
	// actual intersections matter, regardless of ordering or identical data.
	xs := []Candidate{deletedSample("outer", 100, 90), deletedSample("adjacent", 190, 12),
		deletedSample("inner", 131, 2), deletedSample("middle", 186, 2), deletedSample("left", 90, 10)}
	q, e := reviewDeleted(ctx, xs, len(xs))
	if e != nil || q.NTFSOverlapIncomplete || q.NTFSOverlap != 3 {
		t.Fatal(q, e)
	}
	for i, v := range []bool{true, false, true, true, false} {
		if q.overlaps(i) != v {
			t.Fatal(i, q)
		}
	}
	q, e = reviewDeleted(ctx, xs, 4)
	if e != nil || !q.NTFSOverlapIncomplete || q.NTFSOverlap != 0 || q.overlaps(0) {
		t.Fatal(q, e)
	}
	for _, name := range []string{"self", "view", "volume", "version", "tree", "snapshot", "member", "driver", "live", "zero", "absent", "historical"} {
		a, b := deletedSample("a", 50, 10), deletedSample("b", 55, 1)
		switch name {
		case "self":
			b.File.Key = a.File.Key
		case "view":
			b.ViewID = "other"
		case "volume":
			b.File.Key.Volume = "other"
		case "version":
			b.File.Key.StorageVersion = "other"
			b.StorageVersion = "other"
		case "tree":
			b.File.Key.Tree = "other"
		case "snapshot":
			b.File.Key.Snapshot = "other"
		case "member":
			b.File.Runs[0].Member = "other"
		case "driver":
			b.Driver = "ext4"
		case "live":
			b.File.Status = f.Live
		case "historical":
			b.File.Status = f.Historical
		case "zero":
			b.File.Runs[0] = f.Run{State: f.Zero, Span: Span{Length: 1}}
		case "absent":
			b.File.Runs[0] = f.Run{State: f.Missing, Span: Span{Length: 1}}
		}
		if v, e := reviewDeleted(ctx, []Candidate{a, b}, 2); e != nil || v.NTFSOverlapIncomplete || v.NTFSOverlap != 0 {
			t.Fatal(name, v, e)
		}
	}
	c := deletedSample("a", 0, 4096)
	c.File.Key.Stream = "note"
	c.File.Runs = []f.Run{{State: f.Decoded, Span: Span{Length: 4096}, Unit: &f.Unit{Codec: "lznt1", DecodedSize: 4096, Inputs: []f.EncodedRange{
		{Member: "disk", Physical: 20, Length: 3}, {Member: "disk", Physical: 66, Length: 2}}}}}
	parts := []Candidate{c, deletedSample("a", 67, 3), deletedSample("other", 23, 6)}
	q, e = reviewDeleted(ctx, parts, 4)
	if e != nil || q.NTFSOverlap != 2 || q.NTFSOverlapIncomplete || !q.overlaps(0) || !q.overlaps(1) || q.overlaps(2) {
		t.Fatal(q, e)
	}
	ctx2, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := reviewDeleted(ctx2, parts, 4); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, kind := range []string{"wrapped", "unknown", "codec", "no inputs", "empty member", "unbound"} {
		z := deletedSample("z", 5, 8)
		switch kind {
		case "wrapped":
			z.File.Runs[0].Physical = math.MaxInt64 - 3
		case "unknown":
			z.File.Runs[0].State = "other"
		case "codec":
			z.File.Runs[0] = f.Run{State: f.Decoded, Unit: &f.Unit{Codec: "other"}}
		case "no inputs":
			z.File.Runs[0] = f.Run{State: f.Decoded, Unit: &f.Unit{Codec: "lznt1"}}
		case "empty member":
			z.File.Runs[0].Member = ""
		case "unbound":
			z.File.Key.StorageVersion = "absent"
		}
		if v, e := reviewDeleted(ctx, []Candidate{z}, 3); e != nil || !v.NTFSOverlapIncomplete || v.NTFSOverlap != 0 {
			t.Fatal(kind, v, e)
		}
	}
}

// An unbounded pair expansion of this input would have over 500M entries.
func TestDenseDeletedMappings(t *testing.T) {
	if testing.Short() {
		t.Skip("dense sample")
	}
	xs := make([]Candidate, 32768)
	for i := range xs {
		xs[i] = deletedSample(strconv.Itoa(i), 4096, 4096)
	}
	v, e := reviewDeleted(t.Context(), xs, len(xs))
	if e != nil || v.NTFSOverlapIncomplete || v.NTFSOverlap != len(xs) {
		t.Fatal(e, v.NTFSOverlap)
	}
	for i := range xs {
		if !v.overlaps(i) {
			t.Fatal(i)
		}
	}
}

func TestSelectedDeletedWarnings(t *testing.T) {
	ctx := t.Context()
	a, b := deletedSample("a", 10, 5), deletedSample("b", 12, 9)
	live := deletedSample("c", 10, 5)
	live.File.Status = f.Live
	other := deletedSample("d", 10, 5)
	other.Driver = "ext4"
	raw := []Candidate{a, b, live, other}
	full, err := reviewDeleted(ctx, raw, 2)
	if err != nil || full.NTFSOverlap != 2 || full.NTFSOverlapIncomplete {
		t.Fatal(full, err)
	}
	a.NTFSMappingBeforeSelection = full.comparison.BeforeSelection(0, a)
	if a.NTFSMappingBeforeSelection != "shared" {
		t.Fatal(a.NTFSMappingBeforeSelection)
	}
	for _, set := range [][]Candidate{{a}, {a, live, other}, {a, b}} {
		v, e := reviewDeleted(ctx, set, 2)
		want := 1
		if len(set) == 2 {
			want = 2
		}
		if e != nil || !v.overlaps(0) || v.NTFSOverlapIncomplete || v.NTFSOverlap != want {
			t.Fatal(v, e)
		}
	}
	limited, e := reviewDeleted(ctx, raw, 1)
	if e != nil || !limited.NTFSOverlapIncomplete || limited.NTFSOverlap != 0 {
		t.Fatal(limited, e)
	}
	for i, x := range raw {
		hint := limited.comparison.BeforeSelection(i, x)
		if (i < 2 && hint != "incomplete") || (i >= 2 && hint != "") {
			t.Fatal(i, hint)
		}
	}
	for _, hint := range []string{"incomplete", "unknown"} {
		b.NTFSMappingBeforeSelection = hint
		v, e := reviewDeleted(ctx, []Candidate{a, b}, 2)
		if e != nil || !v.NTFSOverlapIncomplete || v.NTFSOverlap != 0 || v.overlaps(0) {
			t.Fatal(v, e)
		}
	}
	a.File.Runs[0].State = f.Zero
	if v, e := reviewDeleted(ctx, []Candidate{a}, 2); e != nil || !v.NTFSOverlapIncomplete || v.overlaps(0) {
		t.Fatal(v, e)
	}
	live.NTFSMappingBeforeSelection = "shared"
	other.NTFSMappingBeforeSelection = "shared"
	if v, e := reviewDeleted(ctx, []Candidate{live, other}, 2); e != nil || v.NTFSOverlapIncomplete || v.NTFSOverlap != 0 {
		t.Fatal(v, e)
	}
}

func FuzzDeletedMappings(fz *testing.F) {
	fz.Add([]byte{1, 0, 3, 0, 2, 2, 2, 0, 3, 1, 7, 0})
	fz.Add([]byte{1, 99, 29, 0, 2, 98, 1, 0, 3, 112, 1, 0, 1, 111, 10, 0})
	fz.Fuzz(func(t *testing.T, data []byte) {
		n := min(28, len(data)/4)
		xs := make([]Candidate, n)
		for i := range xs {
			p := data[4*i:]
			xs[i] = deletedSample(strconv.Itoa(i), int64(p[1]), int64(p[2])+1)
			if p[3]&1 != 0 {
				xs[i].File.Runs[0].Member = "alt"
			}
			if p[3]&2 != 0 {
				xs[i].File.Status = f.Live
			}
			if p[0]&1 != 0 {
				xs[i].File.Runs = append(xs[i].File.Runs, xs[i].File.Runs[0])
			}
		}
		v, e := reviewDeleted(t.Context(), xs, 2*n)
		if e != nil || v.NTFSOverlapIncomplete {
			t.Fatal(e, v)
		}
		want := 0
		var filtered []Candidate
		var expected []bool
		for i, x := range xs {
			a := x.File.Runs[0]
			hit := false
			for j, y := range xs {
				b := y.File.Runs[0]
				if i != j && x.File.Status == f.Deleted && y.File.Status == f.Deleted && a.Member == b.Member &&
					a.Physical < b.Physical+b.Length && b.Physical < a.Physical+a.Length {
					hit = true
					break
				}
			}
			if hit {
				want++
			}
			if data[4*i]&2 != 0 {
				x.NTFSMappingBeforeSelection = v.comparison.BeforeSelection(i, x)
				filtered = append(filtered, x)
				expected = append(expected, hit)
			}
			if hit != v.overlaps(i) {
				t.Fatal(i, want, v)
			}
		}
		selected, err := reviewDeleted(t.Context(), filtered, 2*n)
		if err != nil || selected.NTFSOverlapIncomplete {
			t.Fatal(selected, err)
		}
		kept := 0
		for i, hit := range expected {
			if selected.overlaps(i) != hit {
				t.Fatal(i, hit, selected)
			}
			if hit {
				kept++
			}
		}
		if selected.NTFSOverlap != kept {
			t.Fatal(selected, kept)
		}
		if v.NTFSOverlap != want {
			t.Fatal(v.NTFSOverlap, want)
		}
	})
}
