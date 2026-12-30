package policy_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/policy"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type narrowing struct {
	stage, deny string
	seen        *[]string
}

func (n narrowing) Spec() f.Spec { return f.Spec{Name: "narrow", Version: "1"} }
func (n narrowing) Probe(context.Context, f.Volume) (f.Probe, error) {
	panic("no probing during planning")
}
func (n narrowing) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("no open during planning")
}
func (n narrowing) Methods() []string                        { return []string{"history"} }
func (n narrowing) SelectMethods([]string) (f.Driver, error) { n.stage = "method"; return n, nil }
func (n narrowing) WithReplayPoint(uint64) (f.Driver, error) { n.stage = "point"; return n, nil }
func (n narrowing) WithExpectedFile(f.ExpectedFile) (f.Driver, error) {
	n.stage = "file"
	return n, nil
}
func (n narrowing) ValidateMembers(slots []f.Slot) error {
	*n.seen = append(*n.seen, n.stage)
	if len(slots) != 1 || slots[0].ID != "data" || slots[0].Size != 10 {
		return f.ErrCorrupt
	}
	slots[0].ID = "changed"
	if n.stage == n.deny {
		return f.ErrRange
	}
	return nil
}

func TestValidateMembersAfterBinding(t *testing.T) {
	for _, mode := range []string{"allow", "method", "file", "point"} {
		var seen []string
		reg, e := driver.New(narrowing{deny: mode, seen: &seen})
		if e != nil {
			t.Fatal(e)
		}
		q := fixture(t)
		q.Drivers = []string{"narrow"}
		q.Methods = []string{"history"}
		q.ExpectedFile = &c.ExpectedFile{Object: "7", Generation: "2", Size: 1, SHA256: strings.Repeat("6", 64)}
		q.ReplayAt = "0"
		_, e = policy.PlanWith(reg, q)
		want := []string{"method", "file", "point"}
		if mode == "allow" {
			if e != nil {
				t.Fatal(e)
			}
		} else {
			if !errors.Is(e, c.ErrGrant) || !errors.Is(e, f.ErrRange) {
				t.Fatal(mode, e)
			}
			want = want[:slices.Index(want, mode)+1]
		}
		if !slices.Equal(seen, want) {
			t.Fatal(mode, seen, want)
		}
	}
}
