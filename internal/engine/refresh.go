package engine

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
)

// loadRefresh obtains only sealed marker offsets and their region table
// from the approved work root. It never opens stored paths. The current
// plan is independently authorized, even for fused fingerprinting.
func loadRefresh(p *c.PlanSpec, ds []driver.Driver) (*carve.Refresh, error) {
	q := &p.Request
	id, seal, ok := strings.Cut(q.RefreshIndex, ".")
	if !ok || !job.ValidID(id) || !job.ValidID(seal) || id == p.ID || !q.TrackBatches || !q.SaveIndex || p.Placement != "" {
		return nil, c.ErrGrant
	}
	store, e := job.Open(q.Work, p.WorkObject, id, false, false)
	if e != nil {
		return nil, e
	}
	defer store.Close()
	prior, e := store.Load(id)
	if e != nil {
		return nil, e
	}
	b := &prior.Plan
	old := &b.Request
	s := &prior.Report.Summary
	if b.WorkObject != p.WorkObject || old.Work != q.Work || b.Placement != "" || prior.Phase != "done" ||
		!prior.ValidPreviewState() || prior.Pending != nil || prior.Batch != nil || prior.Staging != nil || prior.Cleanup != "" ||
		s.Status != "completed" && s.Status != "partial" || s.IndexID != q.RefreshIndex ||
		!old.SaveIndex || !old.TrackBatches || !policy.BoundPlan(*b, c.Grant{PlanID: id}) {
		return nil, fmt.Errorf("%w: not the approved batch index", c.ErrIdentity)
	}
	// Load verified the discovery seal (including the ordered marker list
	// and region table). Scope and discovery rules must still be identical.
	if old.Read != q.Read || b.BatchRules != p.BatchRules || !slices.Equal(old.Drivers, q.Drivers) || !sameListing(old.Rules, q.Rules) ||
		s.Scanned != q.Read.Length || s.Unscanned != 0 || prior.Cursor != q.Read.End() || prior.Checked != prior.Markers.Headers() {
		return nil, fmt.Errorf("%w: different signature rules or discovery range", c.ErrIdentity)
	}
	return carve.PrepareRefresh(q.Read, prior.Markers, ds, prior.RegionHashes)
}

func (x *run) bindRefresh() error {
	st := x.state
	q := &st.Plan.Request
	ds, systems, _, e := x.registry.ResolveWithRules(q.Drivers, q.Rules)
	if e != nil {
		return e
	}
	if len(systems) != 0 || len(ds) == 0 {
		return c.ErrCorrupt
	}
	var r *carve.Refresh
	if x.discovery != nil {
		r = x.discovery.refresh
	}
	if r == nil {
		r, e = loadRefresh(&st.Plan, ds)
		if e != nil {
			return e
		}
	}
	if e = r.Match(x.regionHashes); e != nil {
		return e
	}
	if st.Phase == "done" && !bytes.Equal(st.RefreshMask, r.Mask()) {
		return c.ErrIdentity
	}
	if e = r.Confirm(st.Markers, st.Cursor, x.losses, ds); e != nil {
		return e
	}
	x.refresh = r
	return x.ctx.Err()
}
