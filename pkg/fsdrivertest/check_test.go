package fsdrivertest_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	ft "github.com/zorrozou/dre/pkg/fsdrivertest"
)

type example struct {
	mode  string
	calls int
}

func (d *example) Spec() f.Spec {
	if d.mode == "bad-spec" {
		return f.Spec{Name: "X", Version: "1"}
	}
	return f.Spec{Name: "demofs", Version: "1"}
}
func (d *example) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	if d.mode != "probe-cancel" && ctx.Err() != nil {
		return f.Probe{}, ctx.Err()
	}
	p := f.Probe{Matched: true, VolumeID: "demo"}
	switch d.mode {
	case "flip-probe":
		d.calls++
		p.Reason = fmt.Sprint(d.calls)
	case "bad-probe":
		p.VolumeID = ""
	case "unmatched":
		p = f.Probe{Reason: "magic"}
	case "unsupported":
		p.Unsupported = "unknown bit"
	case "swallow-read", "too-much":
		m, _ := v.Single()
		n := m.Size
		if d.mode == "swallow-read" {
			n++
		}
		_ = m.View.Read(ctx, f.Span{Length: n}, func(f.Piece) error { return nil })
	}
	return p, nil
}
func (d *example) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	if d.mode != "open-cancel" && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !p.Matched || p.Unsupported != "" {
		panic("opened rejected volume")
	}
	if d.mode == "nil" {
		return nil, nil
	}
	last := uint64(0)
	return f.ScanFunc(func(ctx context.Context, at uint64, limit int) (f.Batch, error) {
		if d.mode != "next-cancel" && ctx.Err() != nil {
			return f.Batch{}, ctx.Err()
		}
		b := f.Batch{Next: at + 1, Done: at == 1}
		obj := f.Object{Key: f.Key{Volume: "demo", Object: "1", Generation: fmt.Sprint(at)}, Size: 4, Status: f.Live,
			Runs: []f.Run{{Span: f.Span{Length: 2}, State: f.Data, Member: "data"}, {Span: f.Span{Offset: 2, Length: 2}, State: f.Zero, Reason: "sparse"}}}
		switch d.mode {
		case "non-advancing":
			b.Next = at
		case "unbounded":
			b.Done = false
			return b, nil
		case "silent-replay":
			if last != at {
				b.Issues = []f.Finding{{Check: "depends on old cache"}}
			}
		case "changed-order":
			if limit == 1 {
				obj.Key.Generation = fmt.Sprint(1 - at)
			}
		case "missing-object":
			if limit == 1 {
				b.Done = true
			}
		case "duplicate":
			obj.Key.Generation = "0"
			obj.Key.StorageVersion = fmt.Sprint(at)
		case "wrong-volume":
			obj.Key.Volume = "no"
		case "bad-name":
			obj.Links = []f.Link{{Path: "dir/\xff", Visibility: f.Visible, Proven: true, Reason: "bad"}}
		case "bounds":
			obj.Runs[0].Physical = 99
		case "incomplete":
			obj.Unresolved = "missing"
		case "missing-data":
			obj.Runs[0] = f.Run{Span: f.Span{Length: 2}, State: f.Missing, Reason: "absent"}
		}
		b.Objects = []f.Object{obj}
		last = b.Next
		return b, nil
	}), nil
}

func input(t *testing.T) f.Volume {
	t.Helper()
	reader, e := f.ReaderView("data", "1", bytes.NewReader([]byte("abcdef")), 6, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("vol", "1", []f.Member{{ID: "data", Role: "data", Size: 6, Version: "1", View: reader}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}

var id = f.Key{Volume: "demo", Object: "1", Generation: "0"}

func want() map[f.Key]string {
	return map[f.Key]string{id: fmt.Sprintf("%X", sha256.Sum256([]byte("ab\x00\x00")))}
}

func TestReject(t *testing.T) {
	v := input(t)
	for _, kind := range []string{"bad-spec", "bad-probe", "flip-probe", "probe-cancel", "open-cancel", "next-cancel", "nil",
		"non-advancing", "unbounded", "silent-replay", "changed-order", "missing-object", "duplicate", "wrong-volume", "bad-name",
		"incomplete", "missing-data", "bounds", "swallow-read", "too-much", "unsupported", "unmatched"} {
		t.Run(kind, func(t *testing.T) {
			if _, e := ft.Check(t.Context(), &example{mode: kind}, v, ft.Options{MaxBatches: 4, MaxReadBytes: 8, Digests: want()}); e == nil {
				t.Fatal("accepted", kind)
			}
		})
	}
	for _, o := range []ft.Options{
		{BatchSize: 129}, {MaxBatches: -2}, {MaxObjects: 1}, {MaxReadBytes: -2}, {Expect: "unknown"},
		{MaxBodyBytes: 3, Digests: want()}, {Digests: map[f.Key]string{id: strings.Repeat("0", 64)}},
		{Digests: map[f.Key]string{id: "bad"}}, {Digests: map[f.Key]string{{Object: "9", Volume: "demo"}: want()[id]}},
	} {
		if _, e := ft.Check(t.Context(), &example{}, v, o); e == nil {
			t.Fatal(o)
		}
	}
	if _, e := ft.Check(t.Context(), &example{mode: "swallow-read"}, v, ft.Options{}); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	if _, e := ft.Check(t.Context(), &example{mode: "too-much"}, v, ft.Options{MaxReadBytes: 6}); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := ft.Check(ctx, &example{}, v, ft.Options{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestResults(t *testing.T) {
	v := input(t)
	for mode, outcome := range map[string]ft.Outcome{"unmatched": ft.NotMatched, "unsupported": ft.Unsupported} {
		r, e := ft.Check(t.Context(), &example{mode: mode}, v, ft.Options{Expect: outcome})
		if e != nil || r.Objects != 0 || r.Reopens != 0 {
			t.Fatal(r, e)
		}
	}
	d := &example{}
	opts := ft.Options{BatchSize: 1, Digests: want()}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			r, e := ft.Check(t.Context(), d, v, opts)
			if e != nil || r.Objects != 2 || r.Verified != 1 || r.Batches != 2 || r.Reopens != 2 || r.VerifiedBytes != 4 || r.ReadBytes != 2 {
				t.Error(r, e)
			}
		})
	}
	wg.Wait()
}
