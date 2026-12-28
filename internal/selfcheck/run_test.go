package selfcheck

import (
	"context"
	"errors"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type fake struct {
	name    string
	matched bool
	err     error
}

func (x fake) Spec() f.Spec { return f.Spec{Name: x.name, Version: "1"} }
func (x fake) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: x.matched}, x.err
}
func (fake) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) { panic("unexpected Open") }

func TestSelfTestRegistration(t *testing.T) {
	ctx := t.Context()
	var fs []f.Driver
	for _, name := range strings.Fields(requiredFS) {
		fs = append(fs, fake{name: name})
	}
	for i := range fs {
		reg, e := driver.New(append(append([]f.Driver(nil), fs[:i]...), fs[i+1:]...)...)
		if e != nil {
			t.Fatal(e)
		}
		r, e := Run(ctx, reg)
		if !errors.Is(e, c.ErrCorrupt) || r.Passed || len(r.Checks) != 1 || r.Checks[0].Passed || r.Checks[0].Name != "registry" {
			t.Fatal(e, r)
		}
	}
	for _, tc := range []struct {
		where     string
		matched   bool
		err, want error
	}{
		{"ext4", true, nil, c.ErrCorrupt}, {"xfs", false, c.ErrBudget, c.ErrBudget},
		{"btrfs", false, context.Canceled, context.Canceled},
		{"ntfs", false, c.ErrCorrupt, c.ErrCorrupt}, {"overlay", false, nil, c.ErrCorrupt},
	} {
		var drivers []f.Driver
		for _, f := range fs {
			x := f.(fake)
			if x.name == "overlay" {
				x.err = c.ErrCorrupt
			}
			if x.name == tc.where {
				x.matched = tc.matched
				x.err = tc.err
			}
			drivers = append(drivers, x)
		}
		reg, e := driver.New(drivers...)
		if e != nil {
			t.Fatal(e)
		}
		r, e := Run(ctx, reg)
		if !errors.Is(e, tc.want) || r.Passed || len(r.Checks) != 2 || !r.Checks[0].Passed || r.Checks[1].Passed || r.Checks[1].Driver != tc.where {
			t.Fatal(e, r)
		}
	}
}
func TestSelfTestSeams(t *testing.T) {
	ds, e := driver.Select([]string{"gzip"})
	if e != nil {
		t.Fatal(e)
	}
	d := ds[0]
	ctx := t.Context()
	b := Gzip()
	if e = check(ctx, d, b, nil, 9, "passed", int64(len(b))+1); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal(e)
	}
	for i := range b {
		data := Gzip()
		data[i] ^= 1
		if i >= 3 && i < 15 {
			continue
		}
		if e := check(ctx, d, data, nil, 9, "passed", int64(len(b))); !errors.Is(e, c.ErrCorrupt) {
			t.Fatalf("wrong intact judgement at %d: %v", i, e)
		}
	}
	child, stop := context.WithCancel(ctx)
	stop()
	if e := check(child, d, b, nil, 9, "passed", int64(len(b))); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
