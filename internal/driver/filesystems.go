package driver

import (
	"fmt"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	fs "github.com/zorrozou/dre/pkg/fsdriver"
)

// Registry is immutable. Each engine owns its registrations. Runtime discovery
// of executable plugins from the input image is deliberately not supported.
type Registry struct {
	entries []Filesystem
}
type Filesystem struct {
	Spec   fs.Spec
	Driver fs.Driver
}

func New(filesystems ...fs.Driver) (Registry, error) {
	var r Registry
	names := Names()
	for _, d := range filesystems {
		if d == nil {
			return Registry{}, c.ErrGrant
		}
		s := d.Spec()
		if len(s.Name) == 0 || len(s.Name) > 48 || strings.Trim(s.Name, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || s.Name[0] < 'a' || s.Name[0] > 'z' || s.Version == "" || !fs.ValidText(s.Version, 128) || slices.Contains(names, s.Name) {
			return Registry{}, fmt.Errorf("%w: invalid or duplicate filesystem driver", c.ErrGrant)
		}
		r.entries = append(r.entries, Filesystem{Spec: s, Driver: d})
		names = append(names, s.Name)
	}
	slices.SortFunc(r.entries, func(a, b Filesystem) int { return strings.Compare(a.Spec.Name, b.Spec.Name) })
	return r, nil
}
func (r Registry) Names() []string {
	names := Names()
	for _, f := range r.entries {
		names = append(names, f.Spec.Name)
	}
	return names
}
func (r Registry) Resolve(names []string) ([]Driver, []Filesystem, error) {
	if len(names) == 0 {
		return defaults(), nil, nil
	}
	var formats []Driver
	var filesystems []Filesystem
	for _, d := range all {
		if slices.Contains(names, d.Name) {
			formats = append(formats, d)
		}
	}
	for _, d := range r.entries {
		if slices.Contains(names, d.Spec.Name) {
			if d.Spec != d.Driver.Spec() {
				return nil, nil, c.ErrIdentity
			}
			filesystems = append(filesystems, d)
		}
	}
	if len(formats)+len(filesystems) != len(names) {
		return nil, nil, fmt.Errorf("%w: unknown or repeated recovery driver", c.ErrGrant)
	}
	return formats, filesystems, nil
}

// Locators lists drivers that can bound and recheck a possible volume start.
func (r Registry) Locators() []string {
	var names []string
	for _, item := range r.entries {
		if _, ok := item.Driver.(fs.Locator); ok {
			names = append(names, item.Spec.Name)
		}
	}
	return names
}

// LocatorAnchor applies the plan's bounds and takes a stable copy of
// the signature. The driver may reuse its own buffer on a later call.
func LocatorAnchor(spec fs.Spec, l fs.Locator) (c.Anchor, error) {
	pattern, offset := l.Anchor()
	if len(pattern) < 2 || len(pattern) > 256 || offset < 0 || offset > 16<<20 {
		return c.Anchor{}, c.ErrRange
	}
	return c.Anchor{Driver: spec.Name, Offset: offset, Bytes: slices.Clone(pattern)}, nil
}
