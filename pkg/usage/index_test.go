package usage_test

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"reflect"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func observation(a, n int64, k u.Kind, order uint64) u.Observation {
	r := u.Observation{Span: f.Span{Offset: a, Length: n}, Source: "record", Kind: k, Confirmed: true}
	if order != 0 {
		r.At = u.Stamp{Timeline: "a", Order: order}
	}
	return r
}
func TestHistoryOfFreeBytes(t *testing.T) {
	ctx := context.Background()
	v, e := f.ReaderView("volume", "A", bytes.NewReader(make([]byte, 2048)), 2048, nil)
	if e != nil {
		t.Fatal(e)
	}
	set := []u.Observation{
		observation(0, 2048, u.Free, 0),
		observation(256, 256, u.Written, 13),
		observation(256, 256, u.Released, 14),
		observation(512, 256, u.Claimed, 15),
		observation(768, 256, u.Claimed, 15),
		observation(1024, 256, u.Written, 9),
		observation(1280, 256, u.Written, 19),
		observation(1536, 256, u.Shared, 0),
		observation(1792, 256, u.Written, 18),
	}
	set[4].Owner = "self"
	set[6].At.Timeline = "b"
	set[8].Confirmed = false
	ix, e := u.New(v.Descriptor(), set)
	if e != nil {
		t.Fatal(e)
	}
	set[1].Kind = u.Free
	after := u.Stamp{Timeline: "a", Order: 10}
	d, e := ix.Assess(ctx, v.Descriptor(), f.Span{Length: 2048}, after, "self")
	if e != nil || len(d) != 8 {
		t.Fatal(d, e)
	}
	if !d[1].LaterWrite || !d[1].LaterRelease || d[1].Allocation != u.Free || !d[2].LaterClaim || d[3].LaterClaim || !d[5].Unordered || d[6].Allocation != u.Conflict || !d[7].Unconfirmed {
		t.Fatal(d)
	}
	m := f.Member{ID: "member", Size: 2048, View: v}
	runs := []f.Run{{Span: f.Span{Length: 2048}, State: f.Data, Member: "member"}}
	result, n, e := ix.RestrictDeleted(ctx, m, after, "self", runs)
	if e != nil || n != 768 || len(result) != 6 || result[0].Length != 256 || result[1].State != f.Missing || result[2].State != f.Missing || result[3].Length != 768 || result[4].State != f.Missing || result[5].Physical != 1792 {
		t.Fatal(result, n, e)
	}
	if runs[0].Length != 2048 || runs[0].State != f.Data {
		t.Fatal("input mutated")
	}
	b := v.Descriptor()
	b.Version = "B"
	if _, e = ix.Assess(ctx, b, b.Read, after, ""); e == nil {
		t.Fatal("wrong view")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = ix.Assess(ctx, v.Descriptor(), v.Descriptor().Read, after, ""); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestAgainstIndependentPointScan(t *testing.T) {
	rng := rand.New(rand.NewSource(202612))
	d := f.Descriptor{ID: "data", Version: "v", Read: f.Span{Length: 1024}}
	ctx := context.Background()
	stamp := u.Stamp{Timeline: "a", Order: 50}
	for round := 0; round < 40; round++ {
		var records []u.Observation
		for i := 0; i < 150; i++ {
			start := rng.Int63n(1024)
			records = append(records, observation(start, 1+rng.Int63n(1024-start), u.Written, uint64(1+rng.Intn(100))))
		}
		ix, e := u.New(d, records)
		if e != nil {
			t.Fatal(e)
		}
		w := f.Span{Offset: int64(round), Length: 900}
		result, e := ix.Assess(ctx, d, w, stamp, "")
		if e != nil {
			t.Fatal(e)
		}
		slices.Reverse(records)
		second, e := u.New(d, records)
		if e != nil {
			t.Fatal(e)
		}
		again, e := second.Assess(ctx, d, w, stamp, "")
		if e != nil || !reflect.DeepEqual(result, again) {
			t.Fatal(round, "order dependency")
		}
		at := w.Offset
		for _, part := range result {
			if part.Offset != at {
				t.Fatal("gap")
			}
			for ; at < part.End(); at++ {
				after := false
				count := 0
				for _, r := range records {
					if r.Offset <= at && at < r.End() {
						count++
						after = after || r.At.Order > stamp.Order
					}
				}
				if part.LaterWrite != after || len(part.References) != count || part.Allocation != u.Unknown {
					t.Fatal(round, at)
				}
			}
		}
		if at != w.End() {
			t.Fatal("missing tail")
		}
	}
}
