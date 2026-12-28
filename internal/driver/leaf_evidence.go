package driver

import (
	"fmt"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type leafEvidence interface {
	WithLeafEvidence(allocated bool) (f.Driver, error)
}

// BindLeafEvidence configures a per-job copy after method selection.
// Older jobs never opt in implicitly when reopened.
func BindLeafEvidence(systems []Filesystem, q c.Request) error {
	if !q.NoDedup && !q.ScanAllocated {
		return nil
	}
	if !slices.Contains(q.Methods, "ext4.aggressive") {
		return fmt.Errorf("%w: extent page options require ext4 aggressive", c.ErrGrant)
	}
	for i, old := range systems {
		if old.Spec.Name != "ext4" {
			continue
		}
		bind, ok := old.Driver.(leafEvidence)
		if !ok {
			return c.ErrGrant
		}
		d, e := bind.WithLeafEvidence(q.ScanAllocated)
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
		systems[i].Driver = d
		return nil
	}
	return c.ErrGrant
}
