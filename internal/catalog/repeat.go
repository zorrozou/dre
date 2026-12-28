package catalog

import (
	"context"
	"fmt"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A repeat is an observation of the same logical position at the same
// physical address. Equal payloads elsewhere are never a match. Use only
// stable metadata predicates: a listing and its consumer must agree.
func repeatable(o *c.Object) bool {
	if o.Status != f.Historical && o.Status != f.Deleted || o.Size <= 0 || o.Unresolved != "" || o.RequireDigest || o.RequirePartial {
		return false
	}
	if o.Fragment != nil {
		return f.ValidateFragment(*o) == nil
	}
	var cursor int64
	for _, r := range o.Runs {
		if r.Unit != nil || r.State != f.Data && r.State != f.Zero || !r.Valid() || r.Offset != cursor {
			return false
		}
		cursor = r.End()
	}
	return cursor == o.Size
}

// RestrictRepeated applies the default exclusion first, then optionally
// retains other observations of the same directly mapped data. A second
// index keeps hard exclusions even if the same byte is covered by both
// an eligible and an ineligible earlier mapping.
func (a *FragmentCoverage) RestrictRepeated(ctx context.Context, driver string, probe c.Probe, earlier []c.Candidate, o *c.Object, keep bool) (removed, repeated int64, all bool, err error) {
	if o.RepeatedBytes != 0 {
		return 0, 0, false, c.ErrCorrupt
	}
	if !keep || o.Fragment == nil || driver != "ext4" {
		n, skip, e := a.Restrict(ctx, driver, probe, earlier, o)
		return n, 0, skip, e
	}
	base := *o
	base.Evidence = slices.Clone(o.Evidence)
	blocked, _, e := a.Restrict(ctx, driver, probe, earlier, &base)
	if e != nil || blocked == 0 {
		return 0, 0, false, e
	}
	if a.protected == nil {
		a.protected = &FragmentCoverage{hardOnly: true}
	}
	n, skip, e := a.protected.Restrict(ctx, driver, probe, earlier, o)
	if e != nil {
		return 0, 0, false, e
	}
	if n > blocked || skip && n != blocked {
		return 0, 0, false, c.ErrCorrupt
	}
	kept := blocked - n
	if kept > 0 {
		o.RepeatedBytes = kept
		o.Evidence = append(o.Evidence, c.Finding{Check: "duplicate extent mapping", Result: "retained", Reason: fmt.Sprintf("%d already mapped bytes preserved at their original offsets; %d bytes remain excluded by protected mappings or final block tails; no independent EOF or file identity", kept, n)})
	}
	return n, kept, skip, nil
}
