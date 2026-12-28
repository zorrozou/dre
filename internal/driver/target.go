package driver

import (
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// BindTarget follows method selection and, for reformatted volumes,
// binding the current allocation provider. Binding cannot change topology.
func BindTarget(systems []Filesystem, q c.Request) error {
	if q.ExpectedFile == nil {
		return nil
	}
	if len(systems) != 1 || len(q.Drivers) != 1 {
		return c.ErrGrant
	}
	old := systems[0]
	opt, ok := old.Driver.(f.Targeted)
	if !ok {
		return fmt.Errorf("%w: selected method cannot verify an expected file", c.ErrGrant)
	}
	d, e := opt.WithExpectedFile(*q.ExpectedFile)
	if e != nil {
		return e
	}
	if d == nil || d.Spec() != old.Spec {
		return c.ErrIdentity
	}
	_, before := old.Driver.(f.MultiDevice)
	_, after := d.(f.MultiDevice)
	if before != after {
		return c.ErrIdentity
	}
	systems[0].Driver = d
	return nil
}
