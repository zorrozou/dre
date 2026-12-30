package driver

import (
	"fmt"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// UsesPriorExpansion describes the selected method, not the whole driver.
func UsesPriorExpansion(d f.Driver) bool {
	p, ok := d.(f.PriorExpansion)
	return ok && p.UsesPriorExpansion()
}

// BindPrior is deliberately separate from a normal probe. Only one
// filesystem may consume one supplied historical geometry.
func BindPrior(systems []Filesystem, q c.Request) error {
	used := false
	for i, entry := range systems {
		opt, ok := entry.Driver.(f.PriorLayout)
		if !ok {
			continue
		}
		if len(systems) != 1 || q.PriorBlockSize <= 0 || q.ListOnly || q.InspectAllocation.Valid() || q.LayoutOnly || q.FindVolumes || q.InspectMD || q.InspectLVM {
			return fmt.Errorf("%w: select one historical method and a prior block size for recovery", c.ErrGrant)
		}
		options := f.PriorOptions{BlockSize: q.PriorBlockSize, MaxRecord: q.MaxRecord, MaxCandidates: q.Budget.Candidates}
		if UsesPriorExpansion(entry.Driver) {
			options.MaxExpanded = q.MaxExpanded
		}
		if a := q.PriorChain; a != nil {
			support, ok := opt.(f.PriorChains)
			if !ok || !support.SupportsChains() {
				return fmt.Errorf("%w: select a historical chain method", c.ErrGrant)
			}
			options.Chain = f.ChainLimits{MaxDepth: a.MaxDepth, MaxStates: a.MaxStates, MaxWork: a.MaxWork, MaxGaps: a.MaxGaps, MaxGapBytes: a.MaxGapBytes}
		}
		d, err := opt.WithPriorLayout(options)
		if err != nil {
			return err
		}
		if d == nil || d.Spec() != entry.Spec || UsesPriorExpansion(d) != UsesPriorExpansion(entry.Driver) {
			return c.ErrIdentity
		}
		_, oldMulti := entry.Driver.(f.MultiDevice)
		_, newMulti := d.(f.MultiDevice)
		if oldMulti != newMulti {
			return c.ErrIdentity
		}
		systems[i].Driver = d
		used = true
	}
	if !used && (q.PriorBlockSize != 0 || q.PriorChain != nil) {
		return fmt.Errorf("%w: prior block size requires a historical method", c.ErrGrant)
	}
	return nil
}

// BlockSizes validates the driver's static declaration for capabilities
// and planning. Never use a caller-supplied list as the set of valid sizes.
func (s Filesystem) BlockSizes() ([]int64, error) {
	d, ok := s.Driver.(f.BlockProber)
	if !ok {
		return nil, nil
	}
	values := d.BlockSizes()
	if len(values) < 1 || len(values) > 12 {
		return nil, c.ErrCorrupt
	}
	sizes := slices.Clone(values)
	slices.Sort(sizes)
	for i, b := range sizes {
		if b < 512 || b > 1<<20 || b&(b-1) != 0 || i > 0 && b == sizes[i-1] {
			return nil, c.ErrCorrupt
		}
	}
	return sizes, nil
}
