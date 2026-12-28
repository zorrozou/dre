package driver

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate/pattern"
)

const RuleLimit = pattern.MaxRules

// ResolveWithRules creates per-job drivers. No template can shadow a built-in
// or an external filesystem. Re-resolving a sealed plan is idempotent.
func (r Registry) ResolveWithRules(names []string, rules []c.FileRule) ([]Driver, []Filesystem, []c.FileRule, error) {
	if len(rules) == 0 {
		ds, fs, err := r.Resolve(names)
		return ds, fs, nil, err
	}
	if len(rules) > RuleLimit {
		return nil, nil, nil, c.ErrBudget
	}
	ordered := slices.Clone(rules)
	slices.SortFunc(ordered, func(a, b c.FileRule) int { return strings.Compare(a.Name, b.Name) })
	var selected []Driver
	bound := map[string]bool{}
	known := r.Names()
	for i, s := range ordered {
		p, err := pattern.Compile(s)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%w: invalid custom signature definition", err)
		}
		rule := p.Rule()
		name := "custom-" + rule.Name
		if _, seen := bound[name]; seen || slices.Contains(known, name) {
			return nil, nil, nil, fmt.Errorf("%w: conflicting custom signature name", c.ErrGrant)
		}
		bound[name] = false
		for _, prior := range ordered[:i] {
			prior.Name = rule.Name
			if reflect.DeepEqual(prior, rule) {
				return nil, nil, nil, fmt.Errorf("%w: repeated custom signature", c.ErrGrant)
			}
		}
		ordered[i] = rule
		d := Driver{Name: name, Revision: pattern.Version, Header: p.Header(), Offset: rule.Offset, Footer: p.SearchFooter(), Prepare: p.Prepare}
		if rule.Mask != "" {
			d.ProbeSize = p.ProbeSize()
			d.Accept = p.Accept
		}
		selected = append(selected, d)
	}
	var base []string
	for _, name := range names {
		if seen, ok := bound[name]; ok {
			if seen {
				return nil, nil, nil, c.ErrGrant
			}
			bound[name] = true
		} else {
			base = append(base, name)
		}
	}
	if len(base) == 0 {
		return selected, nil, ordered, nil
	}
	ds, fs, e := r.Resolve(base)
	if e != nil {
		return nil, nil, nil, e
	}
	return append(ds, selected...), fs, ordered, nil
}

func (r Registry) StreamDrivers(names []string, rules []c.FileRule) ([]Driver, []c.FileRule, error) {
	if len(rules) == 0 {
		ds, err := Select(names)
		return ds, nil, err
	}
	ds, fs, ordered, e := r.ResolveWithRules(names, rules)
	if e != nil {
		return nil, nil, e
	}
	if len(fs) != 0 {
		return nil, nil, c.ErrGrant
	}
	return ds, ordered, nil
}

func SameRuleNames(a, b []c.FileRule) error {
	for _, x := range a {
		for _, y := range b {
			if x.Name == y.Name && !reflect.DeepEqual(x, y) {
				return fmt.Errorf("%w: custom rule differs between raw and logical views", c.ErrGrant)
			}
		}
	}
	return nil
}
