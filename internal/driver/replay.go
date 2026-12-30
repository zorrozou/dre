package driver

import (
	"fmt"
	"strconv"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// BindReplay applies after method and optional digest selection. The
// operator selects a single recovery method, never an independent live
// view, carving, inspection or an automatically selected driver.
func BindReplay(systems []Filesystem, q c.Request) error {
	if q.ReplayAt == "" {
		return nil
	}
	sequence, e := strconv.ParseUint(q.ReplayAt, 10, 64)
	if e != nil || strconv.FormatUint(sequence, 10) != q.ReplayAt {
		return fmt.Errorf("%w: replay-at expects a canonical decimal sequence", c.ErrRange)
	}
	if len(systems) != 1 || len(q.Drivers) != 1 || len(q.Methods) != 1 ||
		q.Directory != "" || q.IncludeLive || q.InspectAllocation.Valid() || q.InodeInspection() || q.InspectDirectories ||
		q.FindVolumes || q.LayoutOnly || q.InspectMD || q.InspectLVM || q.ProbeBackups || len(q.ProbeBlockSizes) > 0 ||
		q.PriorVolume != "" || q.CurrentDriver != "" || q.RawBlockSize != 0 || q.PriorBlockSize != 0 || q.PriorChain != nil {
		return fmt.Errorf("%w: replay-at requires one historical recovery method", c.ErrGrant)
	}
	old := systems[0]
	selector, ok := old.Driver.(f.ReplaySelector)
	if !ok {
		return fmt.Errorf("%w: selected method does not support replay points", c.ErrGrant)
	}
	d, e := selector.WithReplayPoint(sequence)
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
