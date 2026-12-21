package policy

import (
	"fmt"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

func normalizeProbe(q *c.Request, systems []driver.Filesystem, carvers int, hasMembers bool) error {
	if len(q.ProbeBlockSizes) == 0 {
		q.ProbeBlockSizes = nil
		return nil
	}
	if len(q.Drivers) != 1 || len(systems) != 1 || carvers != 0 || hasMembers ||
		q.PriorBlockSize != 0 || q.PriorChain != nil || len(q.Methods) != 0 ||
		q.InspectAllocation.Valid() || q.InspectMD || q.InspectLVM || q.FindVolumes || q.LayoutOnly ||
		q.IncludeLive || q.AllowPartial || q.ListOnly || q.OuterOnly || q.Directory != "" ||
		len(q.StreamFormats) != 0 || len(q.MatchSHA256) != 0 || q.Selecting() || q.SaveIndex || q.FromIndex != "" {
		return fmt.Errorf("%w: block size probing requires one supported filesystem and no recovery options", c.ErrGrant)
	}
	supported, e := systems[0].BlockSizes()
	if e != nil {
		return e
	}
	if len(supported) == 0 {
		return fmt.Errorf("%w: driver does not probe historical block sizes", c.ErrGrant)
	}
	if len(q.ProbeBlockSizes) > len(supported) {
		return c.ErrRange
	}
	sizes := slices.Clone(q.ProbeBlockSizes)
	slices.Sort(sizes)
	for i, b := range sizes {
		if b > q.Read.Length || !slices.Contains(supported, b) || i > 0 && b == sizes[i-1] {
			return c.ErrRange
		}
	}
	q.ProbeBlockSizes = sizes
	return nil
}
