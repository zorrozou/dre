// Package prior demonstrates a driver which can read a record at a
// historical alignment independently of the replacement volume header.
// These markers stand in for the format-specific validation of a real driver.
package prior_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type standard struct{ size int64 }
type archive struct{ standard }

var _ f.MethodSelector = standard{}
var _ f.PriorLayout = archive{}

func (standard) Spec() f.Spec      { return f.Spec{Name: "recordfs", Version: "1"} }
func (standard) Methods() []string { return []string{"current", "previous"} }
func (standard) SelectMethods(methods []string) (f.Driver, error) {
	if len(methods) == 1 && methods[0] == "previous" {
		return archive{}, nil
	}
	if len(methods) == 1 && methods[0] == "current" {
		return standard{}, nil
	}
	return nil, f.ErrRange
}

func (a archive) WithPriorLayout(opts f.PriorOptions) (f.Driver, error) {
	if (opts.BlockSize != 1024 && opts.BlockSize != 2048) || opts.MaxRecord < 1 || opts.MaxCandidates < 1 {
		return nil, f.ErrRange
	}
	// Each invocation creates a private instance, even on resume.
	return standard{size: opts.BlockSize}, nil
}

func (r standard) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	if m.Size < r.size+5 {
		return f.Probe{}, nil
	}
	b, ok, e := f.Exact(ctx, m.View, r.size, 4)
	magic := "LIVE"
	if r.size > 0 {
		magic = "PAST"
	}
	return f.Probe{Matched: ok && string(b) == magic, VolumeID: fmt.Sprintf("alignment-%d", r.size), BlockSize: max(512, r.size)}, e
}

func (r standard) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	current, e := r.Probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if !p.Matched || current != p {
		return nil, f.ErrCorrupt
	}
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if err := ctx.Err(); err != nil {
			return f.Batch{}, err
		}
		if cursor > 1 || limit < 1 {
			return f.Batch{}, f.ErrRange
		}
		b := f.Batch{Next: 1, Done: true}
		if cursor == 0 {
			obj := f.Object{Key: f.Key{Volume: p.VolumeID, Object: "record"}, Status: f.Historical, Size: 1,
				Runs: []f.Run{{Span: f.Span{Length: 1}, State: f.Data, Physical: r.size + 4, Member: m.ID}}}
			if r.size == 0 {
				obj.Status = f.Live
			}
			b.Objects = []f.Object{obj}
		}
		return b, nil
	}), nil
}

func TestIndependentOrigins(t *testing.T) {
	engine, err := dre.New(standard{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "image")
	data := make([]byte, 3072)
	copy(data, "LIVEC")
	copy(data[1024:], "PASTA")
	copy(data[2048:], "PASTB")
	if err = os.WriteFile(path, data, 0400); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method string
		size   int64
		want   string
	}{
		{"current", 0, "C"}, {"previous", 1024, "A"}, {"previous", 2048, "B"},
		{"current", 1024, ""}, {"previous", 0, ""}, {"previous", 4096, ""},
	} {
		t.Run(fmt.Sprintf("%s-%d", tc.method, tc.size), func(t *testing.T) {
			t.Parallel()
			q := dre.Request{Source: path, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"recordfs"}, Methods: []string{tc.method}, IncludeLive: true, PriorBlockSize: tc.size}
			p, e := engine.Plan(q)
			if tc.want == "" {
				if e == nil {
					t.Fatal("unexpected grantable plan")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			grant := dre.Grant{PlanID: p.ID}
			for _, call := range []func(context.Context, dre.PlanSpec, dre.Grant) (dre.Report, error){engine.Run, engine.Resume} {
				report, e := call(context.Background(), p, grant)
				if e != nil || len(report.Receipts) != 1 {
					t.Fatal(e, report.Summary)
				}
				got, e := os.ReadFile(filepath.Join(q.Output, "job-"+p.ID, report.Receipts[0].File))
				if e != nil || string(got) != tc.want {
					t.Fatal(e, string(got), tc.want)
				}
			}
		})
	}
}
