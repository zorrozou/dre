package fsdriver_test

import (
	"context"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type directoryFixture struct{ f.Driver }

func (directoryFixture) InspectDirectories(context.Context, f.Volume, f.Probe, f.DirectoryOptions) (f.DirectoryReport, error) {
	panic("no read during selection")
}

type directorySelected struct {
	directoryFixture
	separate f.DirectoryInspector
}

func (d directorySelected) DirectoryInspector() f.DirectoryInspector { return d.separate }

func TestDirectoryMethodIsolation(t *testing.T) {
	var def directoryFixture
	cfg := directorySelected{separate: &def}
	if _, ok := f.ForDirectoryInspection(def, true); ok {
		t.Fatal("inherited default")
	}
	if _, ok := f.ForDirectoryInspection(directorySelected{}, true); ok {
		t.Fatal("nil provider")
	}
	if got, ok := f.ForDirectoryInspection(cfg, true); !ok || got != &def {
		t.Fatal(got, ok)
	}
	if got, ok := f.ForDirectoryInspection(cfg, false); !ok || got != cfg {
		t.Fatal(got, ok)
	}
	if _, ok := f.ForDirectoryInspection(nil, false); ok {
		t.Fatal("no driver")
	}
}
