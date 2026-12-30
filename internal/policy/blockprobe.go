package policy

import (
	"fmt"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func normalizeProbe(q *c.Request, systems []driver.Filesystem, carvers int, hasMembers bool) error {
	if len(q.ProbeBlockFormats) > 0 {
		if q.ProbeBackups || len(q.ProbeBlockSizes) == 0 {
			return fmt.Errorf("%w: format selection requires a block size survey", c.ErrGrant)
		}
	} else {
		q.ProbeBlockFormats = nil
	}
	if !q.ProbeBackups && len(q.ProbeBlockSizes) == 0 {
		q.ProbeBlockSizes = nil
		return nil
	}
	if len(q.Drivers) != 1 || len(systems) != 1 || carvers != 0 || hasMembers ||
		q.PriorBlockSize != 0 || q.PriorChain != nil || len(q.Methods) != 0 ||
		q.InspectAllocation.Valid() || q.InspectMD || q.InspectLVM || q.FindVolumes || q.LayoutOnly ||
		q.IncludeLive || q.AllowPartial || q.ListOnly || q.OuterOnly || q.Directory != "" ||
		len(q.StreamFormats) != 0 || len(q.MatchSHA256) != 0 || q.Selecting() || q.SaveIndex || q.FromIndex != "" {
		return fmt.Errorf("%w: metadata probing requires one supported filesystem and no recovery options", c.ErrGrant)
	}
	if q.ProbeBackups {
		if len(q.ProbeBlockSizes) != 0 || q.Output != "" || q.Budget.WriteBytes != 0 {
			return c.ErrGrant
		}
		if _, ok := systems[0].Driver.(f.BackupProber); !ok {
			return fmt.Errorf("%w: driver cannot survey backup headers", c.ErrGrant)
		}
		q.ProbeBlockSizes = nil
		return nil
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
	if len(q.ProbeBlockFormats) != 0 {
		supported, err := systems[0].BlockFormats()
		if err != nil {
			return err
		}
		if len(q.ProbeBlockFormats) > len(supported) {
			return c.ErrGrant
		}
		names := slices.Clone(q.ProbeBlockFormats)
		slices.Sort(names)
		for i, name := range names {
			if i > 0 && name == names[i-1] || !slices.Contains(supported, name) {
				return fmt.Errorf("%w: invalid or repeated block survey format", c.ErrGrant)
			}
		}
		q.ProbeBlockFormats = names
	}
	q.ProbeBlockSizes = sizes
	return nil
}
