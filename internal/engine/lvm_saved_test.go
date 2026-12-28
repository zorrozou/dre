package engine

import (
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestActiveLVM(t *testing.T) {
	q := c.Request{Storage: &c.Storage{Target: "data", Views: []c.LayerSpec{
		{Kind: "lvm2", ID: "log", Inputs: []string{"log0"}},
		{Kind: "slice", ID: "data", Inputs: []string{"disk"}},
	}}}
	aux := c.LVMAssembly{View: "log", LV: "side"}
	ids, version, e := ActiveLVM(q, []c.LVMAssembly{aux})
	if e != nil || len(ids) != 0 || version != "" {
		t.Fatal(e, ids, version)
	}
	for _, list := range [][]c.LVMAssembly{{{View: "other"}}, {aux, aux}, make([]c.LVMAssembly, 65)} {
		if _, _, e = ActiveLVM(q, list); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(e)
		}
	}
	q.Storage.Views[1].Inputs = []string{"log"}
	if _, _, e = ActiveLVM(q, nil); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("missing", e)
	}
	if _, _, e = ActiveLVM(q, []c.LVMAssembly{aux}); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("unchecked proof", e)
	}
	if _, _, e = ActiveLVM(c.Request{}, []c.LVMAssembly{aux}); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("unexpected assembly", e)
	}
}
