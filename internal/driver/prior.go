package driver

import (
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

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
		if d == nil || d.Spec() != entry.Spec {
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
