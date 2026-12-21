package driver

import (
	"context"
	"errors"
	"slices"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type optionDriver struct {
	name   string
	list   []string
	action string
}

func (d optionDriver) Spec() f.Spec      { return f.Spec{Name: d.name, Version: "1"} }
func (d optionDriver) Methods() []string { return d.list }
func (d optionDriver) Probe(context.Context, f.Volume) (f.Probe, error) {
	panic("probe before authorization")
}
func (d optionDriver) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("open before authorization")
}
func (d optionDriver) SelectMethods(names []string) (f.Driver, error) {
	switch d.action {
	case "nil":
		return nil, nil
	case "error":
		return nil, f.ErrRange
	case "identity":
		d.name = "wrong"
	case "topology":
		return addedMember{d}, nil
	}
	names[0] = "mutated"
	return d, nil
}

type addedMember struct{ optionDriver }

func (addedMember) ValidateMembers([]f.Slot) error { return nil }

func TestMethodSelection(t *testing.T) {
	a := optionDriver{"a", []string{"two", "one"}, ""}
	b := optionDriver{"b", []string{"three"}, ""}
	reg, e := New(b, a)
	if e != nil {
		t.Fatal(e)
	}
	_, fs, e := reg.Resolve([]string{"a", "b"})
	if e != nil {
		t.Fatal(e)
	}
	requested := []string{"b.three", "a.two", "a.one"}
	got, e := SelectMethods(fs, requested)
	if e != nil || !slices.Equal(got, []string{"a.one", "a.two", "b.three"}) || requested[0] != "b.three" || a.list[0] != "two" {
		t.Fatal(got, e, requested, a)
	}
	for _, names := range [][]string{{"one"}, {".one"}, {"a."}, {"b.two"}, {"b.three", "b.three"}, {"a.one.x"}, {"x.one"}, {"b.three", "one"}, make([]string, 1025)} {
		if _, e = SelectMethods(slices.Clone(fs), names); e == nil {
			t.Fatal(names)
		}
	}
	for _, bad := range [][]string{nil, {"a", "a"}, {"9"}, {"../name"}, {"a.b"}, {"a_b"}, {""}, make([]string, 65)} {
		d := a
		d.list = bad
		if _, e = (Filesystem{Spec: d.Spec(), Driver: d}).Methods(); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(bad, e)
		}
	}
	for action, want := range map[string]error{"nil": c.ErrIdentity, "identity": c.ErrIdentity, "topology": c.ErrIdentity, "error": f.ErrRange} {
		d := a
		d.action = action
		set := []Filesystem{{Spec: d.Spec(), Driver: d}}
		if _, e = SelectMethods(set, []string{"one"}); !errors.Is(e, want) {
			t.Fatal(action, e)
		}
	}
}
