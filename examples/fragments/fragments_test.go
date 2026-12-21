// Package fragments demonstrates a driver with known file positions but
// no trusted parent record or EOF. It never infers sparse data from gaps.
package fragments_test

import (
	"bytes"
	"context"
	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"os"
	"path/filepath"
	"testing"
)

type driver struct{}

func (driver) Spec() f.Spec { return f.Spec{Name: "pieces", Version: "1"} }
func (driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, 4)
	return f.Probe{Matched: ok && string(b) == "PART" && m.Size == 12, VolumeID: "pieces-1"}, e
}
func (driver) Open(_ context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if cursor > 0 {
			return f.Batch{Done: true}, nil
		}
		o, e := f.FragmentObject(f.Key{Volume: p.VolumeID, Object: "leaf7"}, []f.Run{
			{Span: f.Span{Offset: 1024, Length: 4}, Physical: 8, Member: m.ID, State: f.Data},
			{Span: f.Span{Offset: 8192, Length: 4}, Physical: 4, Member: m.ID, State: f.Data},
		}, "two records on a disconnected page")
		if e != nil {
			return f.Batch{}, e
		}
		return f.Batch{Objects: []f.Object{o}, Next: 1, Done: true}, ctx.Err()
	}), nil
}
func TestDetached(t *testing.T) {
	e, err := dre.New(driver{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "source")
	if err = os.WriteFile(path, []byte("PARTBBBBaaaa"), 0400); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		allow bool
		dir   string
		count int
	}{{false, "", 0}, {true, "old", 0}, {true, "", 2}} {
		q := dre.Request{Work: t.TempDir(), Output: t.TempDir(), Source: path, Drivers: []string{"pieces"}, AllowPartial: tc.allow, Directory: tc.dir}
		p, err := e.Plan(q)
		if err != nil {
			t.Fatal(err)
		}
		g := dre.Grant{PlanID: p.ID}
		r, err := e.Run(context.Background(), p, g)
		if err != nil || len(r.Receipts) != tc.count || len(r.Candidates) != 1 || r.Summary.Status != "partial" {
			t.Fatal(err, r.Summary)
		}
		a := r.Candidates[0]
		if a.Readable != 8 || a.Grade != "partial" || a.File.Size != 7172 || a.File.Fragment.Offset != 1024 || a.File.Runs[1].State != f.Missing {
			t.Fatal(a)
		}
		want := map[int64]string{1024: "aaaa", 8192: "BBBB"}
		for _, r := range r.Receipts {
			b, e := os.ReadFile(filepath.Join(q.Output, "job-"+p.ID, r.File))
			if e != nil || !r.Verified || string(b) != want[r.Logical.Offset] {
				t.Fatal(r, e)
			}
			delete(want, r.Logical.Offset)
		}
		if _, err = e.Resume(context.Background(), p, g); err != nil {
			t.Fatal(err)
		}
	}
}

// A trailing zero can be part of the original file. Keep the raw object
// and expose an optional estimate under a different version key.
func TestTailSpanningMembers(t *testing.T) {
	var devices []f.Member
	for _, id := range []string{"left", "right"} {
		b := []byte{'a', 'b', 0, 0}
		if id == "right" {
			b = make([]byte, 4)
		}
		v, e := f.ReaderView(id, "v", bytes.NewReader(b), 4, nil)
		if e != nil {
			t.Fatal(e)
		}
		devices = append(devices, f.Member{ID: id, Role: "payload", Version: "v", Size: 4, View: v})
	}
	v, e := f.NewVolume("pieces", "batch", devices)
	if e != nil {
		t.Fatal(e)
	}
	obj, e := f.FragmentObject(f.Key{Volume: "pieces", Object: "missing-eof"}, []f.Run{
		{Span: f.Span{Offset: 512, Length: 4}, Member: "left", State: f.Data},
		{Span: f.Span{Offset: 516, Length: 4}, Member: "right", State: f.Data},
	}, "unknown tail")
	if e != nil {
		t.Fatal(e)
	}
	guess, e := v.EstimateTail(context.Background(), obj, 8)
	if e != nil {
		t.Fatal(e)
	}
	guess.Key.Snapshot = "estimate"
	if obj.Size != 8 || guess.Size != 2 || guess.Fragment.Offset != 512 || len(guess.Runs) != 1 ||
		len(obj.Runs) != 2 || guess.Status != f.Historical || obj.Key.Snapshot != "" {
		t.Fatal(obj, guess)
	}
}
