// Package hypotheses illustrates a method that can emit a separately
// labeled hypothetical rendering. The format is invented for this example.
package hypotheses_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"os"
	"path/filepath"
	"testing"
)

type reader struct{ opts f.PriorOptions }
type method struct{ reader }

var _ f.PriorChains = method{}

func (reader) Spec() f.Spec      { return f.Spec{Name: "hypdemo", Version: "1"} }
func (reader) Methods() []string { return []string{"detached"} }
func (reader) SelectMethods(a []string) (f.Driver, error) {
	if len(a) != 1 || a[0] != "detached" {
		return nil, f.ErrRange
	}
	return method{}, nil
}
func (method) SupportsChains() bool { return true }
func (method) WithPriorLayout(opts f.PriorOptions) (f.Driver, error) {
	if opts.BlockSize != 1024 {
		return nil, f.ErrRange
	}
	return reader{opts: opts}, nil
}
func (r reader) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, 4)
	return f.Probe{Matched: r.opts.BlockSize == 1024 && ok && string(b) == "TINY" && m.Size == 38, VolumeID: "demo"}, e
}
func (r reader) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if cursor > 1 || limit <= 0 || !p.Matched {
			return f.Batch{}, f.ErrRange
		}
		batch := f.Batch{Next: 1, Done: true}
		if cursor == 1 || r.opts.Chain.MaxGaps == 0 {
			return batch, nil
		}
		if r.opts.Chain.MaxGapBytes < 8 {
			return f.Batch{}, f.ErrBudget
		}
		// Layout of the tiny input: magic, first byte, last byte, expected
		// digest. No read failure can be substituted for the missing range.
		b, ok, e := f.Exact(ctx, m.View, 4, 34)
		if e != nil || !ok {
			return batch, e
		}
		trial := make([]byte, 10)
		trial[0], trial[9] = b[0], b[1]
		check := sha256.Sum256(trial)
		if !bytes.Equal(check[:], b[2:]) {
			return batch, nil
		}
		obj := f.Object{Key: f.Key{Volume: p.VolumeID, Object: "one"}, Status: f.Historical, Size: 10,
			Runs: []f.Run{
				{Span: f.Span{Length: 1}, Member: m.ID, Physical: 4, State: f.Data},
				{Span: f.Span{Offset: 1, Length: 8}, State: f.AssumedZero, Reason: "trial gap between records"},
				{Span: f.Span{Offset: 9, Length: 1}, Member: m.ID, Physical: 5, State: f.Data},
			}, Evidence: []f.Finding{{Check: "demo checksum", Result: "conditional", Reason: "agreement if the interval is zero"}}}
		view, e := v.MapObject("test", obj)
		if e != nil {
			return batch, e
		}
		if _, ok, e = f.Exact(ctx, view, 0, 10); ok || e != nil {
			return batch, f.ErrCorrupt
		}
		batch.Objects = []f.Object{obj}
		return batch, ctx.Err()
	}), ctx.Err()
}
func TestAssumptionsStayVisible(t *testing.T) {
	original := []byte{'a', 0, 0, 0, 0, 0, 0, 0, 0, 'z'}
	checked := sha256.Sum256(original)
	dir := t.TempDir()
	image := filepath.Join(dir, "disk")
	if e := os.WriteFile(image, append([]byte("TINYaz"), checked[:]...), 0400); e != nil {
		t.Fatal(e)
	}
	engine, e := dre.New(reader{})
	if e != nil {
		t.Fatal(e)
	}
	for _, enabled := range []bool{false, true} {
		q := dre.Request{Source: image, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"hypdemo"}, Methods: []string{"detached"}, PriorBlockSize: 1024, AllowPartial: true}
		if enabled {
			q.PriorChain = &dre.PriorChainOptions{GapPolicy: "zero-hypothesis", MaxGapBytes: 8, MaxGaps: 1}
		}
		plan, e := engine.Plan(q)
		if e != nil {
			t.Fatal(e)
		}
		if enabled {
			q.PriorChain.GapPolicy = "reject"
			if plan.Request.PriorChain.GapPolicy != "zero-hypothesis" {
				t.Fatal("caller mutated planned policy")
			}
		}
		r, e := engine.Run(t.Context(), plan, dre.Grant{PlanID: plan.ID})
		if e != nil {
			t.Fatal(e)
		}
		if !enabled {
			if len(r.Receipts) > 0 || len(r.Candidates) > 0 {
				t.Fatal("implicit authorization")
			}
			continue
		}
		if len(r.Receipts) != 1 || len(r.Candidates) != 1 || r.Summary.Status != "partial" || r.Summary.AssumedZero != 8 {
			t.Fatal(r.Summary)
		}
		x := r.Candidates[0]
		if x.Grade != "hypothesis" || x.Readable != 2 || x.AssumedZero != 8 || x.HypothesisSHA256 != fmt.Sprintf("%x", checked) || r.Receipts[0].AssumedZero != 8 {
			t.Fatal(x)
		}
		got, e := os.ReadFile(filepath.Join(q.Output, "job-"+plan.ID, r.Receipts[0].File))
		if e != nil || !bytes.Equal(got, original) {
			t.Fatal(e, got)
		}
	}
}
