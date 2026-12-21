package graph

import (
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Neither a shared slice nor a PV seen under two input IDs can be
// hidden inside a group of apparently different LVs.
func TestSiblingShape(t *testing.T) {
	leaf := func(id string) content.View {
		return &View{desc: c.ViewDescriptor{ID: id, Kind: "member", Read: c.Span{Length: 1 << 24}, Version: "v"}}
	}
	inputs := map[string]content.View{"one": leaf("one"), "two": leaf("two")}
	lv := func(id string, parents ...string) c.LayerSpec {
		return c.LayerSpec{ID: id, Kind: "lvm2", Length: 1 << 20, Inputs: parents, LVM: &c.LVMOptions{LV: id}}
	}
	md := func(id string, parents ...string) c.LayerSpec {
		return c.LayerSpec{ID: id, Kind: "md", Length: 1 << 23, Inputs: parents}
	}
	x := lv("x", "one", "two")
	y := lv("y", "two", "one")
	z := lv("z", "one", "two")
	ports := []c.Binding{{ID: "x", Role: "log", View: "y"}, {ID: "y", Role: "realtime", View: "z"}}
	good, e := compose(inputs, []c.LayerSpec{z, y, x}, "x", ports, &Resolver{})
	if e != nil || !SharedLVM(good.Target) || len(Companions(good.Target)) != 2 {
		t.Fatal("multiple ports", e)
	}
	for _, layers := range [][]c.LayerSpec{
		{x, y, lv("z", "two")},
		{x, y, md("z", "two")},
		{lv("x", "one", "mirror"), lv("y", "one", "mirror"), lv("z", "one", "mirror"), md("mirror", "one", "two")},
		{lv("x", "m"), lv("y", "m"), lv("z", "m"), md("m", "k"), md("k", "one", "two")},
		{lv("x", "split"), lv("y", "split"), lv("z", "split"), {Kind: "linear", ID: "split", Inputs: []string{"one", "two"}}},
	} {
		if _, e := compose(inputs, layers, "x", ports, &Resolver{}); !errors.Is(e, c.ErrGrant) {
			t.Fatalf("allowed shared inputs %v %v", layers, e)
		}
	}
	for _, proof := range []c.Assembly{{View: "array", Level: 0}, {View: "array", Level: 1, Regions: []c.MDRegion{{}}}, {View: "other", Level: 1}} {
		defs := map[string]c.LayerSpec{"x": lv("x", "array"), "y": lv("y", "array"), "array": md("array", "one", "two")}
		r := &Resolver{Context: context.Background(), Assemblies: []c.Assembly{proof}}
		if _, e := siblingGroups([]string{"x", "y"}, defs, inputs, r); !errors.Is(e, c.ErrGrant) {
			t.Fatal("unsupported backing mapping", e)
		}
	}
}
