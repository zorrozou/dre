package driver

import (
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// No input is needed for an engine to bind the discovery settings.
type priorBinding struct {
	optionDriver
	expand bool
	action string
	seen   f.PriorOptions
}

func (b *priorBinding) UsesPriorExpansion() bool { return b.expand }
func (b *priorBinding) WithPriorLayout(o f.PriorOptions) (f.Driver, error) {
	b.seen = o
	switch b.action {
	case "new":
		cp := *b
		cp.expand = !b.expand
		return &cp, nil
	case "same":
		b.expand = !b.expand
	case "member":
		return addedMember{b.optionDriver}, nil
	case "nil":
		return nil, nil
	case "error":
		return nil, f.ErrRange
	case "spec":
		b.name = "other"
	}
	return b, nil
}

func TestPriorExpansionContract(t *testing.T) {
	q := c.Request{PriorBlockSize: 4096, MaxRecord: 123456, MaxExpanded: 987654, Budget: c.Budget{Candidates: 77}}
	for _, enabled := range []bool{false, true} {
		for _, action := range []string{"stable", "new", "same", "member", "nil", "error", "spec"} {
			d := &priorBinding{optionDriver: optionDriver{name: "sample"}, expand: enabled, action: action}
			fs := []Filesystem{{Spec: d.Spec(), Driver: d}}
			err := BindPrior(fs, q)
			want := f.PriorOptions{BlockSize: q.PriorBlockSize, MaxRecord: q.MaxRecord, MaxCandidates: q.Budget.Candidates}
			if enabled {
				want.MaxExpanded = q.MaxExpanded
			}
			if d.seen != want {
				t.Fatalf("%t %s: options %#v, want %#v", enabled, action, d.seen, want)
			}
			switch action {
			case "stable":
				if err != nil || UsesPriorExpansion(fs[0].Driver) != enabled {
					t.Fatal(enabled, action, err)
				}
			case "error":
				if !errors.Is(err, f.ErrRange) {
					t.Fatal(enabled, action, err)
				}
			default:
				if !errors.Is(err, c.ErrIdentity) {
					t.Fatal(enabled, action, err)
				}
			}
		}
	}
}
