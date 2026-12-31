package engine_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// The full source scanner returns one object, including when the caller
// filters it out. Several independent carve targets overlap its tail or a
// later occupied run. Only one candidate is free and unclaimed.
type orderedImage struct {
	sameSource
	disabled, live, bad bool
}

func (a *orderedImage) OrderedCarveAllocation() bool { return !a.disabled }
func (a *orderedImage) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	original, e := a.sameSource.Open(ctx, v, p)
	if e != nil || !a.live {
		return original, e
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		r, e := original.Next(ctx, cursor, limit)
		if e == nil {
			r.Objects[0].Status = f.Live
			r.Objects[0].Links[0].Visibility = f.Visible
		}
		return r, e
	}), nil
}
func (a *orderedImage) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	for _, row := range []struct {
		s f.Span
		k u.Kind
	}{
		{f.Span{Length: 8192}, u.Free},
		{f.Span{Offset: 8192, Length: 4096}, u.Used},
		{f.Span{Offset: 12288, Length: 4096}, u.Free},
	} {
		if w, ok := q.Clip(row.s); ok {
			if e := emit(u.Observation{Span: w, Kind: row.k, Source: "test map", Confirmed: true}); e != nil {
				return e
			}
		}
	}
	if a.bad {
		return f.ErrGap
	}
	return ctx.Err()
}

func TestOrderedFilesRecovery(t *testing.T) {
	tick := 0
	for _, live := range []bool{false, true} {
		for _, point := range []string{"created", "batch", "validated", "published", "done"} {
			a := &orderedImage{live: live}
			reg, e := driver.New(a)
			if e != nil {
				t.Fatal(e)
			}
			raw := make([]byte, 16384)
			for pos, n := range map[int]int{31: 4272, 4400: 112, 8090: 199, 10240: 148, 14336: 155} {
				copy(raw[pos:], testkit.Envelope(n))
			}
			q := sample(t, raw)
			q.Drivers = []string{"linked", "lucene"}
			q.FreeCarvesOnly = true
			q.ScanConfirmedFree = true
			p, e := policy.PlanWith(reg, q)
			if e != nil || !strings.Contains(p.Algorithm, "+free-scan/1+mapped-scan/1") {
				t.Fatal(p.Algorithm, e)
			}
			g := d.Grant{PlanID: p.ID}
			stop := errors.New("interrupt")
			_, e = engine.RunWith(reg, t.Context(), p, g, false, func(k string) error {
				if k == point {
					return stop
				}
				return nil
			})
			if !errors.Is(e, stop) {
				t.Fatal(point, e)
			}
			a.disabled = true
			if _, e = engine.RunWith(reg, t.Context(), p, g, true, nil); e == nil {
				t.Fatal("accepted withdrawn opt-in")
			}
			a.disabled = false
			a.bad = true
			if _, e = engine.RunWith(reg, t.Context(), p, g, true, nil); e == nil {
				t.Fatal("accepted incomplete partition")
			}
			a.bad = false
			r, e := engine.RunWith(reg, t.Context(), p, g, true, nil)
			if e != nil {
				t.Fatal(point, live, e)
			}
			s := r.Summary.FreeScan
			if s == nil || s.Free != 12288 || s.Eligible != 12288 || s.Occupied != 4096 || s.Skipped != 4096 || s.Unknown != 0 || s.Runs != 2 {
				t.Fatal("accounting", s)
			}
			expect := map[int64]string{31: "claimed", 4400: "claimed", 8090: "used", 14336: "free"}
			files := 0
			verified := map[string][]byte{}
			for _, x := range r.Candidates {
				if x.File != nil {
					if x.CarveSpace != nil || x.File.Key.Object != "12" || live {
						t.Fatal("file target", x.ID)
					}
					files++
					verified[x.ID] = testkit.Envelope(4272)
					continue
				}
				pos := x.Region.Offset
				if x.CarveSpace == nil || expect[pos] == "" || x.CarveSpace.State != expect[pos] {
					t.Fatal("wrong carve evidence", pos, x.CarveSpace, live)
				}
				if pos == 14336 {
					verified[x.ID] = testkit.Envelope(155)
				} else if x.Disposition != "withheld" {
					t.Fatal("delivery", pos, x.Disposition)
				}
				delete(expect, pos)
			}
			if len(expect) != 0 || len(r.Receipts) != len(verified) || (files == 0) != live {
				t.Fatal(expect, files, len(r.Receipts), len(verified))
			}
			for _, rec := range r.Receipts {
				if verified[rec.CandidateID] == nil || !bytes.Equal(read(t, target(p, rec.File)), verified[rec.CandidateID]) {
					t.Fatal("bytes")
				}
				delete(verified, rec.CandidateID)
			}
			if !bytes.Equal(raw, read(t, q.Source)) {
				t.Fatal("source")
			}
			again, e := engine.RunWith(reg, t.Context(), p, g, true, nil)
			if e != nil || !reflect.DeepEqual(again.Receipts, r.Receipts) || !reflect.DeepEqual(again.Candidates, r.Candidates) {
				t.Fatal("repeat", point, e)
			}
			tick++
		}
	}
	fmt.Println("FC07a.6 recovery", tick, tick*2, 4, 1)
}
