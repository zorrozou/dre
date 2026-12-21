// Package methods demonstrates job-specific recovery methods without
// mutable process-wide switches. The example recognizes an invented format.
package methods_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type reader struct{ selected []string }

var _ f.MethodSelector = reader{}

func (reader) Spec() f.Spec      { return f.Spec{Name: "twoways", Version: "1"} }
func (reader) Methods() []string { return []string{"records", "copies"} }
func (r reader) SelectMethods(a []string) (f.Driver, error) {
	for _, n := range a {
		if !slices.Contains(r.Methods(), n) {
			return nil, f.ErrRange
		}
	}
	return reader{selected: slices.Clone(a)}, nil
}
func (reader) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, 4)
	return f.Probe{Matched: ok && m.Size >= 6 && string(b) == "TWO1", VolumeID: "demo"}, e
}
func (r reader) Open(_ context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		b := f.Batch{Next: cursor}
		for b.Next < 2 && len(b.Objects) < limit {
			index := b.Next
			b.Next++
			name := r.Methods()[index]
			if len(r.selected) > 0 && !slices.Contains(r.selected, name) {
				continue
			}
			b.Objects = append(b.Objects, f.Object{
				Key: f.Key{Volume: p.VolumeID, Object: name}, Size: 1, Status: f.Deleted,
				Runs: []f.Run{{Span: f.Span{Length: 1}, State: f.Data, Physical: 4 + int64(index), Member: m.ID}},
			})
		}
		b.Done = b.Next == 2
		return b, ctx.Err()
	}), nil
}

func TestIndependentMethods(t *testing.T) {
	engine, e := dre.New(reader{})
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "img")
	if e = os.WriteFile(path, []byte("TWO1AB"), 0400); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name  string
		input []string
		want  string
	}{
		{"default", nil, "AB"},
		{"current", []string{"records"}, "A"},
		{"copies", []string{"twoways.copies"}, "B"},
		{"both", []string{"records", "twoways.copies"}, "AB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := dre.Request{Source: path, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"twoways"}, Methods: tc.input}
			p, e := engine.Plan(req)
			if e != nil {
				t.Fatal(e)
			}
			if len(p.Request.Methods) != len(tc.input) || !slices.IsSorted(p.Request.Methods) {
				t.Fatal(p)
			}
			grant := dre.Grant{PlanID: p.ID}
			r, e := engine.Run(context.Background(), p, grant)
			if e != nil || len(r.Receipts) != len(tc.want) {
				t.Fatal(e, r.Summary)
			}
			var got []byte
			for _, item := range r.Receipts {
				b, e := os.ReadFile(filepath.Join(req.Output, "job-"+p.ID, item.File))
				if e != nil {
					t.Fatal(e)
				}
				got = append(got, b...)
			}
			slices.Sort(got)
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
			if _, e = engine.Resume(context.Background(), p, grant); e != nil {
				t.Fatal(e)
			}
		})
	}
}
