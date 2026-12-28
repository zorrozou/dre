package usage_test

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type initial struct {
	probe
	provider u.Provider
	proof    string
	failure  error
}

func (d initial) InitialAllocation(context.Context, f.Volume) (u.Provider, string, error) {
	return d.provider, d.proof, d.failure
}

type impostor struct {
	probe
	version string
}

func (d impostor) Spec() f.Spec { return f.Spec{Name: "test", Version: d.version} }

func TestInitialScope(t *testing.T) {
	v := priorVolume(t)
	ctx := t.Context()
	good := initial{provider: probe{}, proof: "exact formatter state"}
	primary, _ := good.Probe(ctx, v)
	for _, d := range []initial{
		{provider: probe{}}, {provider: impostor{version: "2"}, proof: good.proof}, {failure: f.ErrCorrupt},
	} {
		if m, e := u.VerifyInitial(ctx, d, v, primary); e == nil || m != nil {
			t.Fatal(m, e)
		}
	}
	for _, d := range []u.Historian{probe{}, initial{}} {
		if m, e := u.VerifyInitial(ctx, d, v, primary); e != nil || m != nil {
			t.Fatal(m, e)
		}
	}
	for _, p := range []f.Probe{{Matched: true, VolumeID: "wrong"}, {Matched: true, VolumeID: "sample", BlockSize: 8}} {
		if m, e := u.VerifyInitial(ctx, good, v, p); e == nil || m != nil {
			t.Fatal(m, e)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if m, e := u.VerifyInitial(ctx, good, v, primary); m != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(m, e)
	}
}

func TestInitialCoverage(t *testing.T) {
	v := priorVolume(t)
	ctx := t.Context()
	in := u.PriorFile{Key: f.Key{Volume: "old", Object: "8"}, Size: 8, Extents: []u.PriorExtent{fileRun(0, 12, 5), fileRun(5, 7, 3)}}
	query := u.Query{Member: "data", Span: f.Span{Offset: 7, Length: 10}}
	free := func(start, n int64) u.Observation {
		return u.Observation{Span: f.Span{Offset: start, Length: n}, Kind: u.Free, Confirmed: true, Source: "bitmap"}
	}
	facts := []u.Observation{free(7, 3), free(12, 3), free(15, 2)}
	d := initial{provider: probe{obs: facts}, proof: "header"}
	primary, _ := d.Probe(ctx, v)
	m, e := u.VerifyInitial(ctx, d, v, primary)
	if e != nil || m.Probe() != primary || m.Reason() != "header" {
		t.Fatal(m, e)
	}
	if ok, e := m.CheckFree(ctx, v, query, in, 3); e != nil || !ok {
		t.Fatal(ok, e)
	}
	if ok, e := m.CheckFree(ctx, v, query, in, 2); !errors.Is(e, f.ErrBudget) || ok {
		t.Fatal(ok, e)
	}
	if ok, e := m.CheckFree(ctx, f.Volume{}, query, in, 3); e == nil || ok {
		t.Fatal(ok, e)
	}
	for _, bad := range []u.PriorFile{
		{Key: f.Key{Volume: "SA-MPLE", Object: "8"}, Size: 8, Extents: in.Extents},
		{Key: in.Key, Size: 9, Extents: in.Extents},
		{Key: in.Key, Size: 9, Extents: []u.PriorExtent{fileRun(0, 12, 5), fileRun(6, 7, 3)}},
	} {
		if ok, e := m.CheckFree(ctx, v, query, bad, 3); e == nil || ok {
			t.Fatal(ok, e)
		}
	}
	for _, k := range []u.Kind{u.Free, u.Used, u.Shared, u.Reserved, u.Unknown} {
		for _, pos := range []int64{7, 9, 10, 11, 12, 16} {
			obs := free(pos, 1)
			obs.Kind = k
			obs.Confirmed = k != u.Unknown && k != u.Free
			d.provider = probe{obs: append(facts, obs)}
			m, e := u.VerifyInitial(ctx, d, v, primary)
			if e != nil {
				t.Fatal(e)
			}
			ok, e := m.CheckFree(ctx, v, query, in, 4)
			if e != nil || ok != (pos == 10 || pos == 11) {
				t.Fatal(k, pos, ok, e)
			}
		}
	}
}

func FuzzInitialCoverage(fz *testing.F) {
	fz.Add([]byte{0, 0, 1, 2, 3, 4, 0, 0}, uint8(0), uint8(2))
	fz.Add([]byte{0, 0, 0, 0, 0, 0, 0, 0}, uint8(4), uint8(0))
	fz.Fuzz(func(t *testing.T, data []byte, first, size uint8) {
		if len(data) == 0 || len(data) > 64 {
			return
		}
		v := priorVolume(t)
		a := int(first) % len(data)
		b := a + 1 + int(size)%(len(data)-a)
		var obs []u.Observation
		expected := true
		for i := a; i < b; i++ {
			k := data[i] % 7
			if k != 0 {
				expected = false
			}
			if k == 6 {
				continue
			}
			r := u.Observation{Span: f.Span{Offset: int64(i), Length: 1}, Source: "fixture", Confirmed: k < 4}
			r.Kind = []u.Kind{u.Free, u.Used, u.Reserved, u.Shared, u.Unknown, u.Free}[k]
			obs = append(obs, r)
		}
		d := initial{provider: probe{obs: obs}, proof: "checked"}
		p, _ := d.Probe(t.Context(), v)
		m, e := u.VerifyInitial(t.Context(), d, v, p)
		if e != nil {
			t.Fatal(e)
		}
		in := u.PriorFile{Key: f.Key{Volume: "old", Object: "8"}, Size: int64(b - a), Extents: []u.PriorExtent{fileRun(0, int64(a), int64(b-a))}}
		q := u.Query{Member: "data", Span: f.Span{Offset: int64(a), Length: in.Size}}
		got, e := m.CheckFree(t.Context(), v, q, in, 64)
		if e != nil || got != expected {
			t.Fatal(a, b, got, expected, e)
		}
	})
}

func TestProvisionalCannotPromote(t *testing.T) {
	ctx := t.Context()
	v := priorVolume(t)
	d := initial{proof: "new allocation map", provider: probe{obs: []u.Observation{
		observation(3, 10, u.Free, 0), observation(13, 2, u.Used, 0), observation(15, 4, u.Shared, 0)}}}
	p, _ := d.Probe(ctx, v)
	a, e := u.VerifyInitial(ctx, d, v, p)
	if e != nil {
		t.Fatal(e)
	}
	q := u.Query{Member: "data", Span: f.Span{Offset: 3, Length: 20}}
	m, e := a.Provisional(ctx, v, q, "prior", 50)
	if e != nil {
		t.Fatal(e)
	}
	in := u.PriorFile{Key: f.Key{Volume: "prior", Object: "n"}, Size: 20, Extents: []u.PriorExtent{fileRun(0, 3, 20)}}
	report, e := m.Assess(ctx, v, q.Member, in)
	if e != nil || report.VerifyContent != 0 || report.Unknown != 14 || report.CurrentUse != 6 || report.Status != "partial" || report.Segments[0].Disposition != u.InitialFree {
		t.Fatal(report, e)
	}
	if _, e = a.Provisional(ctx, v, q, "sam-ple", 50); e == nil {
		t.Fatal("same volume")
	}
	if _, e = a.Provisional(ctx, f.Volume{}, q, "prior", 50); e == nil {
		t.Fatal("different view")
	}
	if _, e = a.Provisional(ctx, v, q, "prior", 1); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}
