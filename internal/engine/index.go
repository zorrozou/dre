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
	"github.com/zorrozou/dre/internal/source"
)

// Seals bind one completed, unfiltered enumeration to its plan, observed
// bytes (including gaps), topology and exact ordered candidates. Progress
// diagnostics and aliases are part of the index, too. Budget counters change
// on resume, so they do not participate in the stable key.
func sealIndex(st *job.State) (string, error) {
	if st.Plan.HasCarvers() {
		return st.DiscoverySeal()
	}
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

// A device delivery includes the write destination in its placement
// check. An index must additionally bind the input graph and work root
// independently. Derive that evidence only from the CURRENT approved
// plan. Never inspect a pathname supplied by a stored index.
func (x *run) deviceIndexScope() (string, error) {
	p := x.state.Plan
	if p.Placement == "" {
		return "", nil
	}
	inputs := p.Origins
	if p.Request.Storage == nil {
		inputs = []c.Origin{p.Origin}
	}
	scope, e := source.BlockPlacement(inputs, p.Request.Work, "")
	if e != nil {
		return "", e
	}
	if !job.ValidID(scope) {
		return "", c.ErrIdentity
	}
	return scope, nil
}

func (x *run) finishIndex() error {
	st := x.state
	if st.Plan.Request.TrackBatches {
		if e := st.BindRegions(x.regionHashes, x.refresh.Mask()); e != nil {
			return e
		}
	}
	seal, e := sealIndex(st)
	if e != nil {
		return e
	}
	// A previously completed producer keeps its legacy ID on resume.
	if st.Plan.Placement != "" && st.Report.Summary.IndexID != seal {
		scope, err := x.deviceIndexScope()
		if err != nil {
			return err
		}
		seal = job.ScopedIndexID(seal, scope)
		if st.Plan.HasCarvers() {
			st.DiscoveryScope = scope
		}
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
func (x *run) compatibleIndex(old c.PlanSpec, scoped bool) error {
	q := x.state.Plan.Request
	if old.HasCarvers() {
		// A different record or expansion ceiling can change the result of a
		// block classifier. Only reconsider delivery under the same scan rules.
		if q.MaxRecord != old.Request.MaxRecord || q.MaxExpanded != old.Request.MaxExpanded {
			return c.ErrIdentity
		}
		q.OuterOnly = old.Request.OuterOnly
	}
	// For historical discovery the record limit affects the set of viable
	// endings. A cached prefix cannot establish uniqueness outside that limit.
	if q.PriorBlockSize != 0 && q.MaxRecord != old.Request.MaxRecord {
		return fmt.Errorf("%w: incompatible historical record limit", c.ErrIdentity)
	}
	// A compressed historical prefix might be absent at a lower ceiling
	// or unevaluated in an index built with less expansion headroom.
	if policy.PriorExpansionBound(x.state.Plan) && q.MaxExpanded != old.Request.MaxExpanded {
		return fmt.Errorf("%w: incompatible historical expansion limit", c.ErrIdentity)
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
	q.ScanWithHash = old.Request.ScanWithHash
	q.ScanShards = old.Request.ScanShards
	q.TrackBatches = old.Request.TrackBatches
	q.RefreshIndex = old.Request.RefreshIndex
	q.SaveIndex = true
	q.FromIndex = ""
	q.ObjectIDs = nil
	q.CandidateIDs = nil
	q.Directory = ""
	if q.ListOnly || q.ReportOnly {
		q.Output = ""
	}
	q.AllowPartial = q.CopyToLimit || q.JoinFragments
	q.MemberReadRates = old.Request.MemberReadRates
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
	// Only a separately matched source/work digest permits a different
	// destination graph. Every other field, including the block session,
	// work identity and full member layout, remains part of sameListing.
	if scoped {
		if !job.ValidID(old.Placement) || !job.ValidID(want.Placement) {
			return c.ErrIdentity
		}
		old.Placement = want.Placement
	}
	old.Request.AllowPartial = old.Request.CopyToLimit || old.Request.JoinFragments
	if !sameListing(want, old) {
		if old.HasCarvers() {
			return fmt.Errorf("%w: incompatible carving index scope", c.ErrIdentity)
		}
		return fmt.Errorf("%w: incompatible filesystem index scope", c.ErrIdentity)
	}
	return nil
}

// checkedIndex matches the requested seal and verifies the underlying
// view and approved scope before either index consumer uses its evidence.
func (x *run) checkedIndex(carving bool) (*job.State, error) {
	st := x.state
	q := st.Plan.Request
	id, _, ok := strings.Cut(q.FromIndex, ".")
	if !ok || !job.ValidID(id) || id == st.Plan.ID {
		return nil, c.ErrGrant
	}
	store, e := job.Open(q.Work, st.Plan.WorkObject, id, false, false)
	if e != nil {
		return nil, e
	}
	defer store.Close()
	before, e := store.Load(id)
	if e != nil {
		return nil, e
	}
	r := before.Report
	expectsFiles := len(before.Plan.Filesystems) > 0
	if before.Plan.HasCarvers() != carving || (len(r.Filesystems) > 0) != expectsFiles {
		return nil, c.ErrCorrupt
	}
	if !before.ValidPreviewState() || !before.Plan.Request.SaveIndex || before.Phase != "done" || r.Summary.ListOnly != before.Plan.Request.ListOnly ||
		(r.Summary.Status != "completed" && r.Summary.Status != "partial") || r.Summary.IndexID != q.FromIndex ||
		r.Summary.ListOnly && (len(r.Receipts) != 0 || r.Summary.Written != 0) || before.Pending != nil || before.Staging != nil || before.Cleanup != "" ||
		carving && !policy.BoundPlan(before.Plan, c.Grant{PlanID: id}) {
		return nil, c.ErrCorrupt
	}
	if e = verifyHypotheses(before.Plan.Request, &r); e != nil {
		return nil, e
	}
	// Preserve file-image admission order. A changed member window is
	// a scope mismatch even if it also changes the byte fingerprint.
	device := st.Plan.Placement != ""
	if !device {
		if e = x.compatibleIndex(before.Plan, false); e != nil {
			return nil, e
		}
	}
	if before.Digest != st.Digest || !sameListing(r.Layout, st.Report.Layout) || !sameListing(r.Attachments, st.Report.Attachments) || !sameListing(r.Assemblies, st.Report.Assemblies) || !sameListing(r.LVMAssemblies, st.Report.LVMAssemblies) || !sameListing(r.UBI, st.Report.UBI) || !sameListing(r.Images, st.Report.Images) {
		return nil, fmt.Errorf("%w: source image, missing ranges or selected layout changed", c.ErrIdentity)
	}
	// For a file-backed carving job, Load already verified the complete
	// marker seal. Do not serialize its inventory a second time.
	seal := q.FromIndex
	if !carving || device {
		seal, e = sealIndex(before)
		if e != nil {
			return nil, e
		}
	}
	// A matching legacy ID still requires the old placement. A new
	// device ID allows output changes only after a source/work match.
	scoped := seal != q.FromIndex
	if scoped {
		if !device {
			return nil, fmt.Errorf("%w: index contents changed", c.ErrIdentity)
		}
		scope, e := x.deviceIndexScope()
		if e != nil {
			return nil, e
		}
		if job.ScopedIndexID(seal, scope) != q.FromIndex {
			return nil, fmt.Errorf("%w: index contents or device scope changed", c.ErrIdentity)
		}
	}
	if device {
		if e = x.compatibleIndex(before.Plan, scoped); e != nil {
			return nil, e
		}
	}
	if len(r.Candidates) > q.Budget.Candidates {
		return nil, limitMatches
	}
	if e = x.ctx.Err(); e != nil {
		return nil, e
	}
	return before, nil
}

func (x *run) fromIndex() (c.Report, error) {
	before, e := x.checkedIndex(false)
	if e != nil {
		return c.Report{}, e
	}
	r, q := before.Report, x.state.Plan.Request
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

func indexScopeError(p c.PlanSpec) error {
	kind := "filesystem"
	if p.HasCarvers() {
		kind = "carving"
	}
	return fmt.Errorf("%w: incompatible %s index scope (volume, replay point, declared gaps or physical capture)", c.ErrIdentity, kind)
}

// A mismatch is terminal only if the complete previous index and its
// exact identifier agree. A match here never authorizes reusing an index.
func conflictingIndexScope(p c.PlanSpec) bool {
	old := job.ConflictingIndex(p)
	if old == nil {
		return false
	}
	seal, e := sealIndex(old)
	return e == nil && seal == p.Request.FromIndex
}
