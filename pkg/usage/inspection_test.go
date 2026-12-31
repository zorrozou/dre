package usage_test

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"testing"
)

type namedInspector struct {
	probe  // embeds ordinary provider and history, neither a grant for this method
	answer u.Provider
}

func (m namedInspector) AllocationInspector() u.Provider { return m.answer }

type foreignInspector struct{ probe }

func (foreignInspector) Spec() f.Spec { return f.Spec{Name: "test", Version: "2"} }

func TestInspectionBinding(t *testing.T) {
	ordinary := &probe{}
	if got, ok := u.ForInspection(ordinary, false); !ok || got != ordinary {
		t.Fatal("default driver changed")
	}
	for _, d := range []f.Driver{nil, ordinary, namedInspector{}, namedInspector{answer: foreignInspector{}}} {
		if got, ok := u.ForInspection(d, true); ok || got != nil {
			t.Fatalf("selected method accepted %T", d)
		}
	}
	mode := &namedInspector{answer: ordinary}
	if got, ok := u.ForInspection(mode, true); !ok || got != ordinary {
		t.Fatal("lost explicit binding")
	}
	if got, ok := u.ForInspection(mode, false); !ok || got != mode {
		t.Fatal("unexpected binding")
	}
}
