package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/policy"
	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type sampleFS struct{ mode string }

func (drv sampleFS) Spec() f.Spec { return f.Spec{Name: "sample", Version: "1-" + drv.mode} }
func (drv sampleFS) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	p := f.Probe{Matched: true, VolumeID: "abc", Reason: "example"}
	if drv.mode == "unsupported" {
		p.Unsupported = "unknown feature"
	}
	return p, nil
}
func (drv sampleFS) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if drv.mode == "stalled" {
			return f.Batch{}, nil
		}
		if cursor == 0 {
			// A span with known zeros, a missing span and a discontiguous last part.
			o := f.Object{Status: f.Deleted, Key: f.Key{Volume: p.VolumeID, Object: "123", Generation: "2"}, Size: 10, Links: []f.Link{
				{Path: "documents/name", Visibility: f.Hidden, Proven: true, Reason: "hidden under another layer"},
				{Path: "documents/alias", Visibility: f.Deleted, Proven: false, Reason: "parent generation missing"},
				{Path: "reports/actual", Visibility: f.Deleted, Proven: true, Reason: "known parent"}},
				Runs: []f.Run{
					{Span: f.Span{Length: 2}, State: f.Data, Member: "data", Physical: 6},
					{Span: f.Span{Offset: 2, Length: 2}, State: f.Zero, Reason: "known hole"},
					{Span: f.Span{Offset: 4, Length: 3}, State: f.Missing, Reason: "lost"},
					{Span: f.Span{Offset: 7, Length: 3}, State: f.Data, Member: "data", Physical: 1},
				}}
			if drv.mode == "sparse" {
				o.Runs[2] = f.Run{Span: o.Runs[2].Span, State: f.Zero, Reason: "sparse"}
			}
			return f.Batch{Objects: []f.Object{o}, Next: 5}, nil
		}
		if cursor != 5 {
			return f.Batch{}, f.ErrRange
		}
		return f.Batch{Next: 10, Done: true}, nil
	}), nil
}
func TestFilesystemCursor(t *testing.T) {
	for _, mode := range []string{"sparse", "stalled", "partial", "unsupported", "hidden", "authorized"} {
		t.Run(mode, func(t *testing.T) {
			q := sample(t, []byte("0123456789"))
			q.Drivers = []string{"sample"}
			q.AllowPartial = true
			if mode == "hidden" {
				q.Directory = "documents"
			}
			if mode == "authorized" {
				q.Directory = "reports"
			}
			reg, e := driver.New(sampleFS{mode})
			if e != nil {
				t.Fatal(e)
			}
			p, e := policy.PlanWith(reg, q)
			if e != nil {
				t.Fatal(e)
			}
			g := d.Grant{PlanID: p.ID}
			ctx := context.Background()
			halt := errors.New("pause")
			r, e := engine.RunWith(reg, ctx, p, g, false, func(stage string) error {
				if stage == "filesystem-batch" {
					return halt
				}
				return nil
			})
			if mode == "stalled" {
				if !errors.Is(e, d.ErrCorrupt) {
					t.Fatal(e)
				}
				return
			}
			if mode == "unsupported" {
				if e != nil || r.Summary.Status != "partial" || len(r.Receipts) != 0 {
					t.Fatal(e, r)
				}
				return
			}
			if !errors.Is(e, halt) || r.Filesystems[0].Cursor != 5 || len(r.Receipts) != 0 {
				t.Fatal(e, r)
			}
			r, e = engine.RunWith(reg, ctx, p, g, true, nil)
			if e != nil || len(r.Candidates) != 1 || r.Filesystems[0].Batches != 2 {
				t.Fatal(e, r)
			}
			want := []string{"67", "\x00\x00", "123"}
			if mode == "sparse" {
				want = []string{"67\x00\x00\x00\x00\x00123"}
			}
			if mode == "hidden" {
				want = nil
			}
			if len(r.Receipts) != len(want) {
				t.Fatal(r)
			}
			for i, rec := range r.Receipts {
				if string(read(t, target(p, rec.File))) != want[i] {
					t.Fatal(i, rec)
				}
			}
		})
	}
}
