package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
)

// Seals bind one completed, unfiltered enumeration to its plan, observed
// bytes (including gaps), topology and exact ordered candidates. Progress
// diagnostics and aliases are part of the index, too. Budget counters change
// on resume, so they do not participate in the stable key.
func sealIndex(st *job.State) (string, error) {
	snapshot := st.Report
	snapshot.Summary = c.Summary{}
	b, e := json.Marshal(struct {
		Version     string
		Plan        c.PlanSpec
		Fingerprint string
		Inventory   c.Report
	}{"dre/index/1", st.Plan, st.Digest, snapshot})
	if e != nil {
		return "", e
	}
	digest := sha256.Sum256(b)
	return st.Plan.ID + "." + hex.EncodeToString(digest[:]), nil
}

func (x *run) finishIndex() error {
	st := x.state
	seal, e := sealIndex(st)
	if e != nil {
		return e
	}
	if st.Report.Summary.IndexID != "" && st.Report.Summary.IndexID != seal {
		return c.ErrIdentity
	}
	st.Report.Summary.IndexID = seal
	return x.event("index-ready")
}

// Reconstruct the indexed plan from the CURRENT authorized inputs. Never
// open a pathname found in the referenced index. Planning an index only
// needs the approved work root, not the old destination.
func (x *run) compatibleIndex(old c.PlanSpec) error {
	q := x.state.Plan.Request
	// For historical discovery the record limit affects the set of viable
	// endings. A cached prefix cannot establish uniqueness outside that limit.
	if q.PriorBlockSize != 0 && q.MaxRecord != old.Request.MaxRecord {
		return fmt.Errorf("%w: incompatible historical record limit", c.ErrIdentity)
	}
	// A report may inspect an existing index without requiring access to the
	// old output path. Compare approved input scope, never delivery authority.
	if q.ReportOnly && !old.Request.ReportOnly && !old.Request.ListOnly {
		old.Request.ReportOnly = true
		if !old.Request.CopyToLimit {
			old.Request.Budget.WriteBytes = 0
		}
		old.Algorithm += policy.ReportVersion
	}
	q.ReportOnly = old.Request.ReportOnly
	q.ListOnly = old.Request.ListOnly
	// The current delivery grant, not the index, selects any extra copy.
	q.Trim = old.Request.Trim
	q.PortableNames = old.Request.PortableNames
	q.JoinFragments = old.Request.JoinFragments
	q.CopyToLimit = old.Request.CopyToLimit
	q.Jobs = old.Request.Jobs
	q.PreviewBudget = old.Request.PreviewBudget
	q.MatchSHA256 = old.Request.MatchSHA256
	q.StreamFormats = old.Request.StreamFormats
	q.StreamRules = old.Request.StreamRules
	q.SaveIndex = true
	q.FromIndex = ""
	q.ObjectIDs = nil
	q.CandidateIDs = nil
	q.Directory = ""
	if q.ListOnly || q.ReportOnly {
		q.Output = ""
	}
	q.AllowPartial = q.CopyToLimit || q.JoinFragments
	q.Budget = old.Request.Budget
	q.MaxRecord = old.Request.MaxRecord
	q.MaxExpanded = old.Request.MaxExpanded
	q.Window = old.Request.Window
	want, e := policy.PlanWith(x.registry, q)
	if e != nil {
		return e
	}
	want.ID = ""
	old.ID = ""
	old.Request.Output = want.Request.Output
	old.OutputObject = want.OutputObject
	old.Request.AllowPartial = old.Request.CopyToLimit || old.Request.JoinFragments
	if !sameListing(want, old) {
		return fmt.Errorf("%w: incompatible filesystem index scope", c.ErrIdentity)
	}
	return nil
}

func (x *run) fromIndex() (c.Report, error) {
	st := x.state
	q := st.Plan.Request
	id, _, ok := strings.Cut(q.FromIndex, ".")
	if !ok || !job.ValidID(id) || id == st.Plan.ID {
		return c.Report{}, c.ErrGrant
	}
	store, e := job.Open(q.Work, st.Plan.WorkObject, id, false, false)
	if e != nil {
		return c.Report{}, e
	}
	defer store.Close()
	before, e := store.Load(id)
	if e != nil {
		return c.Report{}, e
	}
	r := before.Report
	if !before.ValidPreviewState() || !before.Plan.Request.SaveIndex || before.Phase != "done" || r.Summary.ListOnly != before.Plan.Request.ListOnly ||
		(r.Summary.Status != "completed" && r.Summary.Status != "partial") || r.Summary.IndexID != q.FromIndex ||
		r.Summary.ListOnly && (len(r.Receipts) != 0 || r.Summary.Written != 0) || before.Pending != nil || before.Staging != nil || before.Cleanup != "" || len(r.Filesystems) == 0 {
		return c.Report{}, c.ErrCorrupt
	}
	if e = verifyHypotheses(before.Plan.Request, &r); e != nil {
		return c.Report{}, e
	}
	if e = x.compatibleIndex(before.Plan); e != nil {
		return c.Report{}, e
	}
	if before.Digest != st.Digest || !sameListing(r.Layout, st.Report.Layout) || !sameListing(r.Attachments, st.Report.Attachments) || !sameListing(r.Assemblies, st.Report.Assemblies) || !sameListing(r.LVMAssemblies, st.Report.LVMAssemblies) || !sameListing(r.UBI, st.Report.UBI) || !sameListing(r.Images, st.Report.Images) {
		return c.Report{}, fmt.Errorf("%w: source image, missing ranges or selected layout changed", c.ErrIdentity)
	}
	seal, e := sealIndex(before)
	if e != nil {
		return c.Report{}, e
	}
	if seal != q.FromIndex {
		return c.Report{}, fmt.Errorf("%w: index contents changed", c.ErrIdentity)
	}
	if len(r.Candidates) > q.Budget.Candidates {
		return c.Report{}, limitMatches
	}
	if e = x.ctx.Err(); e != nil {
		return c.Report{}, e
	}
	// Use only the driver's metadata. Even a previously delivered file must
	// pass the new plan's content checks and independent delivery restrictions.
	vol, e := catalog.Volume(x.view)
	if e != nil {
		return c.Report{}, e
	}
	probes := map[string]c.Probe{}
	for _, p := range r.Filesystems {
		if p.Filtered != 0 {
			return c.Report{}, c.ErrCorrupt
		}
		probes[p.Driver.Name] = p.Probe
	}
	q.ListOnly = true
	for i, a := range r.Candidates {
		if e = x.ctx.Err(); e != nil {
			return c.Report{}, e
		}
		if a.File == nil || a.ID != catalog.FileID(a.Driver, a.File.Key) || a.ViewID != vol.ID() || a.File.Key.StorageVersion != x.storageVersion {
			return c.Report{}, c.ErrCorrupt
		}
		r.Candidates[i], e = catalog.File(x.ctx, vol, q, a.Driver, probes[a.Driver], *a.File)
		if e != nil {
			return c.Report{}, e
		}
	}
	return c.Report{Filesystems: r.Filesystems, Candidates: r.Candidates}, nil
}
