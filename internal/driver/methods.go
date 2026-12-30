package driver

import (
	"fmt"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	fs "github.com/zorrozou/dre/pkg/fsdriver"
)

// Methods returns a checked, private copy, safe to expose in capabilities.
func (s Filesystem) Methods() ([]string, error) {
	sel, ok := s.Driver.(fs.MethodSelector)
	if !ok {
		return nil, nil
	}
	return checkedNames(sel.Methods(), 64)
}

// BlockFormats is exposed only by a driver that also supports a size survey.
func (s Filesystem) BlockFormats() ([]string, error) {
	p, ok := s.Driver.(fs.BlockFormatProber)
	if !ok {
		return nil, nil
	}
	return checkedNames(p.BlockFormats(), 16)
}

func checkedNames(a []string, limit int) ([]string, error) {
	if len(a) == 0 || len(a) > limit {
		return nil, c.ErrCorrupt
	}
	a = slices.Clone(a)
	slices.Sort(a)
	for i, n := range a {
		if n == "" || len(n) > 48 || n[0] < 'a' || n[0] > 'z' || strings.Trim(n, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || i > 0 && n == a[i-1] {
			return nil, c.ErrCorrupt
		}
	}
	return a, nil
}

// SelectMethods only replaces entries in the private slice returned by
// Resolve. The registry and all per-job driver instances stay independent.
func SelectMethods(systems []Filesystem, requested []string) ([]string, error) {
	if len(requested) == 0 {
		return nil, nil
	}
	if len(requested) > 1024 {
		return nil, c.ErrRange
	}
	selected := make(map[string][]string)
	for _, name := range requested {
		driver, mode, qualified := strings.Cut(name, ".")
		if !qualified && len(systems) == 1 {
			driver, mode = systems[0].Spec.Name, name
		}
		if driver == "" || mode == "" || slices.Contains(selected[driver], mode) {
			return nil, fmt.Errorf("%w: ambiguous, empty or duplicate recovery method", c.ErrGrant)
		}
		selected[driver] = append(selected[driver], mode)
	}
	var normalized []string
	for i, s := range systems {
		modes := selected[s.Spec.Name]
		if len(modes) == 0 {
			continue
		}
		available, e := s.Methods()
		if e != nil {
			return nil, e
		}
		slices.Sort(modes)
		for _, mode := range modes {
			if !slices.Contains(available, mode) {
				return nil, fmt.Errorf("%w: unknown recovery method for %s", c.ErrGrant, s.Spec.Name)
			}
			normalized = append(normalized, s.Spec.Name+"."+mode)
		}
		selector, ok := s.Driver.(fs.MethodSelector)
		if !ok {
			return nil, c.ErrGrant
		}
		d, e := selector.SelectMethods(slices.Clone(modes))
		if e != nil {
			return nil, e
		}
		if d == nil || d.Spec() != s.Spec {
			return nil, c.ErrIdentity
		}
		_, before := s.Driver.(fs.MultiDevice)
		_, after := d.(fs.MultiDevice)
		if before != after {
			return nil, c.ErrIdentity
		}
		systems[i].Driver = d
	}
	if len(normalized) != len(requested) {
		return nil, fmt.Errorf("%w: recovery method requires its filesystem driver", c.ErrGrant)
	}
	return normalized, nil
}
