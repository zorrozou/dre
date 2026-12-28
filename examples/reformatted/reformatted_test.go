// Package reformatted demonstrates using two drivers against the same
// authorized address space. The new driver never enumerates current files.
// A toy copy pair replaces a real format's historical integrity checks.
package reformatted_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type previous struct{}
type record struct {
	previous
	id      string
	witness u.Historian
}
type replacement struct{ version string }

var _ u.Reformatted = record{}
var _ u.Historian = replacement{}
var _ u.PaddingProvider = replacement{}
var _ u.WholeUnitHistory = replacement{}

// Every record in this sample occupies a complete unit. Real formats
// must use the actual allocation origin when extending historical claims.
func (d replacement) WholeUnitHistory() u.Historian { return d }

func (previous) Spec() f.Spec      { return f.Spec{Name: "original", Version: "1"} }
func (previous) Methods() []string { return []string{"past"} }
func (d previous) SelectMethods(names []string) (f.Driver, error) {
	if len(names) != 1 || names[0] != "past" {
		return nil, f.ErrRange
	}
	return record{}, nil
}
func (previous) Probe(context.Context, f.Volume) (f.Probe, error)           { return f.Probe{}, nil }
func (previous) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) { return nil, f.ErrRange }

func (d record) WithCurrentVolume(id string, witness u.Historian) (f.Driver, error) {
	if id != "old-A" || witness == nil {
		return nil, f.ErrRange
	}
	d.id, d.witness = id, witness
	return d, nil
}

func (d record) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	if d.witness == nil {
		return f.Probe{}, f.ErrRange
	}
	p, e := d.witness.Probe(ctx, v)
	if e != nil || !p.Matched || p.Unsupported != "" || p.VolumeID == "" || p.VolumeID == d.id {
		return f.Probe{}, e
	}
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	b, ok, e := f.Exact(ctx, m.View, 512, 5)
	if e != nil || !ok || string(b) != d.id {
		return f.Probe{}, e
	}
	return f.Probe{Matched: true, VolumeID: d.id, BlockSize: 512}, nil
}
func (d record) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	check, e := d.Probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if !p.Matched || check != p {
		return nil, f.ErrCorrupt
	}
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	key := f.Key{Volume: d.id, Object: "record"}
	in := u.PriorFile{Key: key, Size: 2, Extents: []u.PriorExtent{{Span: f.Span{Length: 2}, Physical: 517}}}
	_, span, e := u.NormalizePrior(in)
	if e != nil {
		return nil, e
	}
	// One map may serve any number of old records inside the query.
	index, e := u.PreparePrior(ctx, d.witness, v, u.Query{Span: span, Member: m.ID}, d.id, 32)
	if e != nil {
		return nil, e
	}
	r, e := index.Assess(ctx, v, m.ID, in)
	if e != nil {
		return nil, e
	}
	if r == nil || r.VerifyContent != in.Size {
		return f.ObjectList{}, nil
	}
	// Current free space alone does not establish surviving bytes.
	pair, ok, e := f.Exact(ctx, m.View, 517, 2)
	if e != nil {
		return nil, e
	}
	if !ok || pair[0] != pair[1] {
		return f.ObjectList{}, nil
	}
	obj := f.Object{Key: key, Status: f.Historical, Size: 1, Runs: []f.Run{{Span: f.Span{Length: 1}, Member: m.ID, State: f.Data, Physical: 517}}}
	return f.ObjectList{Objects: []f.Object{obj}}, nil
}

// The sample has no corroborated alignment gap. Never classify the
// unexamined bytes following a table as free or padding.
func (replacement) AlignmentPadding(ctx context.Context, v f.Volume, p f.Probe, member string) (f.Span, error) {
	return f.Span{}, ctx.Err()
}

func (d replacement) Spec() f.Spec { return f.Spec{Name: "replacement", Version: d.version} }
func (replacement) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("the witness must never enumerate objects")
}
func (replacement) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, 5)
	if e != nil || !ok || string(b) != "new-B" {
		return f.Probe{}, e
	}
	return f.Probe{Matched: true, VolumeID: string(b), BlockSize: 512}, nil
}
func state(ctx context.Context, v f.Volume) (byte, error) {
	m, e := v.Single()
	if e != nil {
		return 0, e
	}
	b, ok, e := f.Exact(ctx, m.View, 5, 1)
	if e != nil {
		return 0, e
	}
	if !ok {
		return 0, f.ErrCorrupt
	}
	return b[0], nil
}
func (replacement) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	s, e := state(ctx, v)
	if e != nil {
		return e
	}
	if q.Offset != 517 || q.Length != 2 {
		return f.ErrRange
	}
	k := u.Free
	if s == 'U' {
		k = u.Used
	} else if s != 'F' && s != 'G' {
		return f.ErrCorrupt
	}
	return emit(u.Observation{Span: q.Span, Kind: k, Source: "map", Confirmed: true})
}
func (replacement) AllocationHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	s, e := state(ctx, v)
	if e != nil || s != 'G' {
		return e
	}
	return emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: "record history"})
}

func TestReformatted(t *testing.T) {
	a, e := dre.New(previous{}, replacement{"1"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := dre.New(previous{}, replacement{"2"})
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		header, copy string
		deliver      bool
	}{
		{"new-BF", "old-AXX", true}, {"new-BU", "old-AXX", false}, {"new-BG", "old-AXX", false},
		{"new-BF", "old-AXY", false}, {"new-BF", "old-CXX", false}, {"new-DF", "old-AXX", false},
	} {
		t.Run(tc.header+tc.copy, func(t *testing.T) {
			t.Parallel()
			raw := make([]byte, 1024)
			copy(raw, tc.header)
			copy(raw[512:], tc.copy)
			path := filepath.Join(t.TempDir(), "image")
			if e := os.WriteFile(path, raw, 0400); e != nil {
				t.Fatal(e)
			}
			q := dre.Request{Source: path, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"original"}, Methods: []string{"past"}, PriorVolume: "old-A", CurrentDriver: "replacement"}
			p, e := a.Plan(q)
			if e != nil || p.CurrentFilesystem == nil || *p.CurrentFilesystem != (replacement{"1"}).Spec() {
				t.Fatal(e, p.CurrentFilesystem)
			}
			g := dre.Grant{PlanID: p.ID}
			report, e := a.Run(t.Context(), p, g)
			if e != nil || len(report.Receipts) > 1 || (len(report.Receipts) == 1) != tc.deliver {
				t.Fatal(e, report.Summary)
			}
			if !tc.deliver {
				return
			}
			got, e := os.ReadFile(filepath.Join(q.Output, "job-"+p.ID, report.Receipts[0].File))
			if e != nil || string(got) != "X" {
				t.Fatal(e, string(got))
			}
			if _, e := b.Resume(t.Context(), p, g); e == nil {
				t.Fatal("changed witness accepted")
			}
			if _, e := a.Resume(t.Context(), p, g); e != nil {
				t.Fatal(e)
			}
			for _, name := range []string{"", "original", "unknown"} {
				q.CurrentDriver = name
				if _, e := a.Plan(q); e == nil {
					t.Fatal("accepted invalid witness", name)
				}
			}
		})
	}
}
