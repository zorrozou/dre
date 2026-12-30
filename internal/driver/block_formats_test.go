package driver

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type namedSurvey struct {
	optionDriver
	names []string
}

func (s namedSurvey) BlockSizes() []int64    { return []int64{1024} }
func (s namedSurvey) BlockFormats() []string { return s.names }
func (s namedSurvey) ProbeBlocks(context.Context, f.Volume, f.BlockOptions) ([]f.BlockEvidence, error) {
	panic("unexpected survey")
}

func TestBlockFormatNames(t *testing.T) {
	d := namedSurvey{optionDriver: optionDriver{name: "sample"}, names: []string{"zip", "gzip"}}
	entry := Filesystem{Spec: d.Spec(), Driver: d}
	names, err := entry.BlockFormats()
	if err != nil || !slices.Equal(names, []string{"gzip", "zip"}) {
		t.Fatal(names, err)
	}
	names[0] = "replaced"
	if !slices.Equal(d.names, []string{"zip", "gzip"}) {
		t.Fatal("declaration modified")
	}
	for _, bad := range [][]string{nil, {""}, {"gzip", "gzip"}, {"File"}, {"1demo"}, {"bad/token"}, {strings.Repeat("a", 49)}, make([]string, 17)} {
		d.names = bad
		entry.Driver = d
		if _, e := entry.BlockFormats(); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(bad, e)
		}
	}
	entry.Driver = d.optionDriver
	names, err = entry.BlockFormats()
	if err != nil || names != nil {
		t.Fatal(names, err)
	}
}
