package policy

import (
	"fmt"

	"github.com/zorrozou/dre/internal/carve/raw"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// Raw export selects all readable, nonzero blocks in the granted range.
// It cannot inherit a restriction defined only on individual objects.
// An explicit list of signature drivers may run in the same job.
func rawDrivers(q c.Request, formats []driver.Driver, systems []driver.Filesystem) ([]driver.Driver, error) {
	if q.RawBlockSize == 0 {
		return formats, nil
	}
	if !raw.Valid(q.RawBlockSize) {
		return nil, fmt.Errorf("%w: raw block size must be a power of two from 512 through 65536", c.ErrRange)
	}
	if len(systems) != 0 || len(q.StreamFormats) != 0 || q.Directory != "" || q.IncludeLive || q.OuterOnly ||
		q.Selecting() || len(q.MatchSHA256) != 0 || q.PriorFile != nil || q.ExpectedFile != nil || q.CurrentDriver != "" ||
		q.InspectAllocation != (c.Span{}) || q.ProbeBackups || len(q.ProbeBlockSizes) != 0 || q.PriorVolume != "" || q.PriorChain != nil ||
		q.ListOnly || q.SaveIndex || q.FromIndex != "" || q.InspectMD || q.InspectLVM || q.LayoutOnly || q.FindVolumes || len(q.Methods) != 0 {
		return nil, fmt.Errorf("%w: raw blocks require a separate grant from filesystem recovery, object filters and inspection", c.ErrGrant)
	}
	if len(q.Drivers) == 0 && len(q.Rules) == 0 {
		return nil, nil
	}
	return formats, nil
}
