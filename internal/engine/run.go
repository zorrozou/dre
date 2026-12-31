// Package engine coordinates read-only discovery, validation and receipt-backed publication.
package engine

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/carve/raw"
	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/export"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/layout/graph"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/internal/source"
	"github.com/zorrozou/dre/internal/validate"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Hook observes checkpoints and in-progress operations synchronously,
// without source bytes. Production entry points leave it unset.
type Hook func(event string) error
type run struct {
	free           *u.FreeRanges
	regionHashes   []byte
	refresh        *carve.Refresh
	discovery      *hashDiscovery
	pages          *job.PageWriter
	inspect        *inspection
	raw            *raw.Plan
	storageVersion string
	registry       driver.Registry
	ctx            context.Context
	hook           Hook
	store          *job.Store
	state          *job.State
	file           *source.Set
	view           content.View
	meter          *content.Meter
	losses         []c.Span
	prior          int64
}

// fingerprint is a bounded-memory comparison of the authorized bytes and their
// separate loss map. Chunk boundaries do not enter either digest.
func (checks *memberChecks) fingerprint(ctx context.Context, id string, v content.View, losses *[]c.Span, obs *observation) (string, error) {
	var observed int64
	var regions *carve.RegionBuilder
	if checks.trackBatches && id == "data" {
		var e error
		regions, e = carve.NewRegionBuilder(v.Descriptor().Read)
		if e != nil || len(checks.regionHashes) != 0 {
			return "", c.ErrCorrupt
		}
	}
	var blocks *raw.Builder
	if id == "data" && checks.block != 0 {
		if checks.raw != nil {
			return "", c.ErrCorrupt
		}
		var e error
		blocks, e = raw.New(v, checks.block, checks.partial)
		if e != nil {
			return "", e
		}
	}
	if obs != nil {
		obs.coverage = &c.Coverage{Span: v.Descriptor().Read}
	}
	body := sha256.New()
	gaps := sha256.New()
	var current c.Span
	flush := func() {
		if current.Length > 0 {
			var b [16]byte
			binary.BigEndian.PutUint64(b[:8], uint64(current.Offset))
			binary.BigEndian.PutUint64(b[8:], uint64(current.Length))
			gaps.Write(b[:])
			*losses = append(*losses, current)
			current = c.Span{}
		}
	}
	e := checks.discovery.read(ctx, id, v, regions, func(p content.Piece) error {
		if blocks != nil {
			if e := blocks.Add(p); e != nil {
				return e
			}
		}
		if e := obs.add(p); e != nil {
			return e
		}
		if len(*losses) > 65536 {
			return c.ErrBudget
		}
		if len(p.Bytes) == 0 {
			if current.Length == 0 {
				current = p.Span
			} else {
				current.Length += p.Length
			}
		} else {
			flush()
			body.Write(p.Bytes)
			observed += int64(len(p.Bytes))
		}
		return nil
	})
	if e != nil {
		return "", e
	}
	flush()
	if regions != nil {
		checks.regionHashes, e = regions.Finish()
		if e != nil {
			return "", e
		}
	}
	if blocks != nil {
		checks.raw, e = blocks.Finish()
		if e != nil {
			return "", e
		}
	}
	raw := body.Sum(nil)
	if checks.wanted(id) {
		if err := checks.record(id, observed, len(*losses) != 0 || observed != v.Descriptor().Read.Length, hex.EncodeToString(raw)); err != nil {
			return "", err
		}
	}
	sum := sha256.Sum256(append(raw, gaps.Sum(nil)...))
	return hex.EncodeToString(sum[:]), nil
}

func Run(ctx context.Context, p c.PlanSpec, g c.Grant, resume bool, h Hook) (c.Report, error) {
	return RunWith(driver.Registry{}, ctx, p, g, resume, h)
}
func RunWith(reg driver.Registry, ctx context.Context, p c.PlanSpec, g c.Grant, resume bool, h Hook) (c.Report, error) {
	return executeJob(reg, ctx, p, g, resume, h, nil)
}
func executeJob(reg driver.Registry, ctx context.Context, p c.PlanSpec, g c.Grant, resume bool, h Hook, inspect *inspection) (out c.Report, runErr error) {
	var empty c.Report
	if err := policy.ValidateWith(reg, p, g); err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	// Rebuild the canonical plan; do not keep mutable caller-owned slices.
	p, err := policy.PlanWith(reg, p.Request)
	if err != nil {
		return empty, err
	}
	if p.ID != g.PlanID {
		return empty, c.ErrIdentity
	}
	checks := newMemberChecks(p.Request)
	if p.Request.ScanWithHash {
		drivers, systems, _, e := reg.ResolveWithRules(p.Request.Drivers, p.Request.Rules)
		if e != nil {
			return empty, e
		}
		if len(drivers) == 0 || len(systems) != 0 {
			return empty, c.ErrGrant
		}
		checks.discovery = &hashDiscovery{request: p.Request, drivers: drivers}
		// For a streaming refresh the approved marker table must be available
		// before the first source read. Never open paths from the old plan.
		if p.Request.RefreshIndex != "" {
			checks.discovery.refresh, e = loadRefresh(&p, drivers)
			if e != nil {
				return empty, e
			}
		}
	}
	origins := p.Origins
	if p.Request.Storage == nil {
		origins = []c.Origin{p.Origin}
	}
	f, err := source.OpenSet(origins)
	if err != nil {
		return empty, err
	}
	defer f.Close()
	if err = f.BindPlacement(p); err != nil {
		return empty, err
	}
	s, err := job.Open(p.Request.Work, p.WorkObject, p.ID, true, !resume)
	if err != nil {
		// A fresh run can exhaust the directory or lock-file quota
		// before there is a store in which to record its first stop.
		// A resume has unknown prior progress until its state is loaded.
		if !resume && inspect == nil {
			if code := StorageStopCode(err); code != "" {
				return c.Report{Summary: c.Summary{
					JobID: p.ID, Status: "interrupted", StopPhase: "workspace",
					StopCode: code, StopSaveFailed: true, Unscanned: p.Request.Read.Length,
				}}, err
			}
		}
		return empty, err
	}
	defer s.Close()
	var st *job.State
	var prior int64
	if resume {
		var seal string
		st, err = s.LoadWithDigest(p.ID, &seal)
		if err != nil {
			return empty, err
		}
		if inspect != nil && !sameListing(p, st.Plan) {
			return empty, c.ErrIdentity
		}
		if err = policy.ValidateWith(reg, st.Plan, g); err != nil {
			return empty, err
		}
		if st.IndexStopped() {
			return st.Report, indexScopeError(p)
		}
		if inspect != nil {
			if e := inspect.bind(st, seal); e != nil {
				return empty, e
			}
		}
		prior = st.Report.Summary.ReadBytes
	} else {
		if inspect == nil && conflictingIndexScope(p) {
			if err = ctx.Err(); err != nil {
				return empty, err
			}
			blocked := job.IndexStop(p).Report
			why := indexScopeError(p)
			if e := s.SaveIndexStop(p); e != nil {
				blocked.Summary.StopSaveFailed = true
				return blocked, errors.Join(why, e)
			}
			return blocked, why
		}
		st = &job.State{Plan: p, Phase: "scan", Cursor: p.Request.Read.Offset}
		st.Report.Summary = c.Summary{JobID: p.ID, Status: "scanning", Unscanned: p.Request.Read.Length}
		if n := p.Request.PreviewBudget; n > 0 {
			st.Report.Summary.PreviewUsage = &c.PreviewUsage{Limit: n}
		}
		if p.Request.ProbeBackups {
			st.Report.Summary.BackupSurvey = &c.BackupSurvey{}
		}
		if len(p.Request.ProbeBlockSizes) > 0 {
			st.Report.Summary.BlockProbe = incompleteProbe("not all requested sizes have been checked")
		}
	}
	limit := p.Request.Budget.ReadBytes
	if limit == 0 {
		limit = math.MaxInt64
	}
	if limit > 0 {
		if prior >= limit {
			return empty, c.ErrBudget
		}
		limit -= prior
	}
	rates, err := policy.ReadRates(p.Request, p.Origin, p.Origins)
	if err != nil {
		return empty, err
	}
	newMeter := content.NewPacedJobMeter
	if p.Request.ScanConfirmedFree {
		newMeter = content.NewFragmentedJobMeter
	}
	meter, err := newMeter(limit, rates)
	if err != nil {
		return empty, err
	}
	if inspect != nil {
		defer func() {
			if runErr != nil {
				if p.Placement != "" {
					if e := f.Check(); e != nil {
						runErr = errors.Join(runErr, e)
						return
					}
				}
				runErr = inspect.recordFailure(s, p.ID, meter.ReadBytes(), runErr)
			}
		}()
	}
	if err = verifyCapture(ctx, p.Request, f, meter, st, resume); err != nil {
		return empty, err
	}
	resolver := &graph.Resolver{Context: ctx}
	v, err := graph.Open(p, f, meter, resolver)
	if err != nil {
		return empty, err
	}
	if resume && (!reflect.DeepEqual(resolver.Assemblies, st.Report.Assemblies) || !reflect.DeepEqual(resolver.LVM, st.Report.LVMAssemblies) || !reflect.DeepEqual(resolver.UBI, st.Report.UBI) || !reflect.DeepEqual(resolver.Images, st.Report.Images)) {
		return empty, c.ErrIdentity
	}
	st.Report.UBI = resolver.UBI
	st.Report.Images = resolver.Images
	st.Report.Assemblies = resolver.Assemblies
	st.Report.LVMAssemblies = resolver.LVM
	var losses []c.Span
	var obs *observation
	if resolver.NAND || len(resolver.UBI) > 0 || len(resolver.Assemblies) > 0 || len(resolver.LVM) > 0 || len(resolver.Images) > 0 {
		obs = &observation{}
	}
	scoped, layout, digest, err := checks.resolveView(ctx, v, p.Request, &losses, obs)
	if err != nil {
		return empty, err
	}
	if obs != nil {
		if resume && !reflect.DeepEqual(st.Report.Coverage, obs.coverage) {
			return empty, c.ErrIdentity
		}
		st.Report.Coverage = obs.coverage
	}
	if !p.Request.InodeInspection() && st.Report.Inodes != nil || !p.Request.InspectDirectories && st.Report.Directories != nil {
		return empty, c.ErrCorrupt
	}
	if p.Request.InspectMD {
		digest, err = inspectMD(ctx, st, scoped, resume)
	} else if p.Request.InspectLVM {
		digest, err = inspectLVM(ctx, st, scoped, resume)
	} else if p.Request.InspectAllocation.Valid() || p.Request.InspectDirectories || p.Request.InodeInspection() {
		if len(p.Request.MemberSHA256) > 0 {
			digest, err = checks.bindAttachments(ctx, st, scoped, digest, resume)
			if err != nil {
				return empty, err
			}
		}
		if layout == nil || layout.Selected != nil {
			if p.Request.InodeInspection() {
				digest, err = inspectInodes(ctx, reg, st, scoped, resume, digest)
			} else if p.Request.InspectDirectories {
				digest, err = inspectDirectories(ctx, reg, st, scoped, resume, digest)
			} else {
				digest, err = inspectAllocation(ctx, reg, st, scoped, resume, digest)
			}
		} else if st.Report.Allocation != nil || st.Report.Directories != nil || st.Report.Inodes != nil {
			return empty, c.ErrIdentity
		}
	} else {
		if st.Report.Allocation != nil {
			return empty, c.ErrCorrupt
		}
		if p.Request.FastListing() {
			h := sha256.Sum256([]byte("listing/1:" + p.ID + ":" + digest))
			digest = hex.EncodeToString(h[:])
		}
		digest, err = checks.bindAttachments(ctx, st, scoped, digest, resume)
	}
	if err != nil {
		return empty, err
	}
	if err = checks.finish(&st.Report, resume); err != nil {
		return empty, err
	}
	if err = f.Check(); err != nil {
		return empty, err
	}
	if resume && st.Digest != digest {
		return empty, c.ErrIdentity
	}
	if err = bindLayout(st, scoped, layout, resume); err != nil {
		return empty, err
	}
	st.Digest = digest
	x := run{regionHashes: checks.regionHashes, discovery: checks.discovery, inspect: inspect, raw: checks.raw, storageVersion: storageVersion(p.Request, resolver.LVM), registry: reg, ctx: ctx, hook: h, store: s, state: st, file: f, view: scoped, meter: meter, prior: prior, losses: losses}
	if err = x.bindCarveSelection(resume); err != nil {
		return empty, err
	}
	if p.Request.ScanWithHash {
		if err = x.confirmDiscovery(); err != nil {
			return empty, err
		}
	}
	if err = x.bindFreeScan(resume); err != nil {
		return empty, err
	}
	if err = x.bindRaw(resume); err != nil {
		return empty, err
	}
	if !resume {
		if err = x.save("created"); err != nil {
			if code := StorageStopCode(err); code != "" {
				s := &st.Report.Summary
				s.Status = "interrupted"
				s.StopPhase = st.Phase
				s.StopCode = code
				s.StopSaveFailed = true
			}
			return st.Report, err
		}
	}
	if resume && p.Request.RefreshIndex != "" {
		if err = x.bindRefresh(); err != nil {
			return empty, err
		}
	}
	if resume && p.HasCarvers() && st.Report.Summary.ReusedIndex != "" {
		if err = x.recheckDiscovery(); err != nil {
			return empty, err
		}
	}
	if err = x.process(); err != nil {
		if inspect != nil {
			return empty, err
		}
		// Never advance an interrupted cursor. The last committed checkpoint
		// remains authoritative if its own storage became unavailable.
		snap, loadErr := s.Load(p.ID)
		if loadErr == nil {
			snap.Report.Summary.StopPhase = st.Phase
			snap.Report.Summary.Status, snap.Report.Summary.StopCode = stopReason(err, p.Request.Budget.ReadBytes > 0 && meter.Denied())
			snap.Report.Summary.ScanProgress = snap.ScanCheckpoint(errors.Is(err, c.ErrScanTime))
			if p.Request.ProbeBackups {
				snap.Phase = "scan"
				snap.Report.Summary.BackupSurvey = &c.BackupSurvey{}
				snap.Report.BackupLayouts = nil
			}
			if len(p.Request.ProbeBlockSizes) > 0 {
				snap.Phase = "scan"
				snap.Report.Summary.BlockProbe = incompleteProbe("the probe did not finish")
				snap.Report.BlockSizes = nil
			}

			snap.Report.Summary.ReadBytes = prior + meter.ReadBytes()
			if p.Placement != "" {
				if e := f.Check(); e != nil {
					snap.Report.Summary.StopSaveFailed = true
					return snap.Report, errors.Join(err, e)
				}
			}
			if e := s.Save(snap); e != nil {
				// Replace may have reached the directory sync. Only the live
				// caller can know that persistence was not confirmed.
				snap.Report.Summary.StopSaveFailed = true
				err = errors.Join(err, e)
			}
			return snap.Report, err
		}
		return empty, errors.Join(err, loadErr)
	}
	return st.Report, nil
}

func (x *run) event(kind string) error {
	if x.hook != nil {
		return x.hook(kind)
	}
	return nil
}

func (x *run) save(kind string) error {
	st := x.state
	if st.Plan.Placement != "" {
		if e := x.file.Check(); e != nil {
			return e
		}
	}
	s := &st.Report.Summary
	s.StopCode = ""
	s.StopPhase = ""
	s.ExportWorkers = st.Plan.Request.ExportWidth()
	s.ReportOnly = st.Plan.Request.ReportOnly
	s.ListOnly = st.Plan.Request.ListOnly
	s.ScanProgress = st.ScanCheckpoint(false)
	s.ReadBytes = x.prior + x.meter.ReadBytes()
	bound := x.view.Descriptor().Read
	if s.CarveSelection != nil {
		bound = s.CarveSelection.Discovery
	}
	s.Scanned = st.Cursor - bound.Offset
	s.Unscanned = bound.End() - st.Cursor
	s.Gaps = st.Markers.Gaps
	// A selected header may describe bytes beyond the discovery scope.
	if s.CarveSelection != nil {
		s.Gaps = x.losses
	}
	if x.raw != nil && len(st.Plan.Request.Drivers) == 0 {
		s.Gaps = x.losses
	} else if !st.Plan.Request.FindVolumes && len(st.Plan.Filesystems) == len(st.Plan.Request.Drivers) {
		s.Scanned = 0
		s.Unscanned = 0
		s.Gaps = x.losses
	}
	if layoutReportOnly(st) && !st.Plan.Request.FindVolumes {
		s.Scanned = 0
		s.Unscanned = 0
		s.Gaps = nil
	}
	if err := x.recordFreeScan(); err != nil {
		return err
	}
	s.Volumes = len(st.Report.Volumes)
	s.Candidates = len(st.Report.Candidates)
	s.Delivered = len(st.Report.Receipts)
	save := x.store.Save
	if x.pages != nil {
		save = x.pages.Save
	}
	if err := save(st); err != nil {
		return err
	}
	return x.event(kind)
}

func (x *run) scanPass(ctx context.Context, q c.Request, drivers []driver.Driver) error {
	st := x.state
	s := &st.Report.Summary
	var err error
	if err = st.Markers.CheckRuns(drivers, q, st.Cursor); err != nil {
		return err
	}
	if st.Phase == "scan" && len(drivers) == 0 {
		st.Phase = "filesystem"
	}
	if st.Phase == "scan" {
		s.Status = "scanning"
		batch := carve.BatchBytes
		// Keep restarts practical for very small reads. Both sizes obey every block grid.
		if q.Budget.ScanSeconds > 0 && q.Window < 1024 {
			batch = 256 << 10
		}
		stop := q.Read.End()
		if s.CarveSelection != nil {
			stop = s.CarveSelection.Discovery.End()
		}
		for st.Cursor < stop {
			n := min(int64(batch), stop-st.Cursor)
			if e := ctx.Err(); e != nil {
				return e
			}
			if x.free != nil {
				bound := x.view.Descriptor().Read
				if stop != bound.End() {
					return c.ErrIdentity
				}
				end, e := carve.FreeBatchEnd(x.free, bound, st.Cursor, int64(batch))
				if e != nil {
					return e
				}
				n = end - st.Cursor
			}
			allowance := q.Budget.Candidates*4 - st.Markers.Count()
			w := c.Span{Offset: st.Cursor, Length: n}
			var e error
			if x.free != nil {
				before := x.meter.ReadBytes()
				e = st.Markers.ExtendFree(ctx, x.view, w, allowance, q, x.free, drivers...)
				if e == nil {
					s.FreeScan.SearchRead += x.meter.ReadBytes() - before
				}
			} else if x.refresh.Reuse(w) {
				e = x.refresh.Copy(&st.Markers, w, x.losses, allowance, drivers)
			} else {
				e = st.Markers.Extend(ctx, x.view, w, allowance, q, drivers...)
			}
			if e != nil {
				return e
			}
			st.Cursor += n
			if e = x.file.Check(); e != nil {
				return e
			}
			if e = x.save("batch"); e != nil {
				return e
			}
		}
		st.Phase = "validate"
	}
	if q.TrackBatches && !st.Markers.MatchGaps(x.losses, q.Read, q.Read) {
		return c.ErrIdentity
	}
	if st.Phase == "validate" {
		s.Status = "validating"
		// Markers are now fixed. Each iteration appends all accepted alternatives of
		// exactly one checked header before advancing the durable count.
		x.pages = x.store.BeginValidation(st)
		defer func() { x.pages = nil }()
		pass := carve.NewEvaluator(x.view, q, drivers, st.Markers)
		for st.Checked < st.Markers.Headers() {
			if e := ctx.Err(); e != nil {
				return e
			}
			name, start, matches, e := pass.Check(ctx, st.Checked)
			if e != nil {
				return e
			}
			unused := q.Budget.Candidates - len(st.Report.Candidates)
			if s.CarveSelection != nil {
				unused = s.CarveSelection.Remaining(unused)
			}
			if len(matches) > unused {
				return limitMatches
			}
			// Commit all alternatives together. A timed interruption may save a
			// prefix of checked headers, never part of the current header.
			accepted := st.Report.Candidates
			var outside, excluded, withheld int
			var grades, scores, unrated int
			alternative := validate.Alternatives(matches)
			for _, m := range matches {
				// Keep the original alternative set even if a later filter hides
				// one endpoint. A selection cannot make the other end certain.
				if a := s.CarveSelection; a != nil {
					span, err := m.Region(q.Read, start, q.MaxRecord)
					if err != nil {
						return err
					}
					if span.Offset < a.Starts.Offset || span.Offset >= a.Starts.End() {
						outside++
						continue
					}
					if !q.CarveFilter.SizeAllowed(span.Length) {
						excluded++
						continue
					}
				}
				a, e := catalog.Build(ctx, x.view, q, name, start, m, alternative)
				if e != nil {
					return e
				}
				if f := q.CarveFilter; f != nil {
					if !f.GradeAllowed(a.Grade) {
						grades++
						continue
					}
					if f.MinConfidence != nil && *f.MinConfidence > 0 {
						if a.ReferenceScore == nil {
							unrated++
							continue
						}
						if a.ReferenceScore.Points < *f.MinConfidence {
							scores++
							continue
						}
					}
				}
				if x.storageVersion != "" {
					a.StorageVersion = x.storageVersion
					a.ID += "-" + x.storageVersion
				}
				if a.Disposition == "withheld" {
					withheld++
				}
				accepted = append(accepted, a)
			}
			st.Report.Candidates = accepted
			s.Withheld += withheld
			if a := s.CarveSelection; a != nil {
				a.Outside += outside
				a.SizeExcluded += excluded
				a.GradeExcluded += grades
				a.ScoreExcluded += scores
				a.UnratedExcluded += unrated
			}
			st.Checked++
			if x.hook != nil && q.Budget.ScanSeconds > 0 {
				if e = x.event("checked"); e != nil {
					return e
				}
			}
			if st.Checked%32 == 0 {
				if e = x.save("validation-batch"); e != nil {
					return e
				}
			}
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		st.Phase = "filesystem"
	}
	return ctx.Err()
}

func (x *run) process() error {
	st := x.state
	q := st.Plan.Request
	s := &st.Report.Summary
	if !st.ValidPreviewState() {
		return c.ErrCorrupt
	}
	if !q.ProbeBackups && (s.BackupSurvey != nil || len(st.Report.BackupLayouts) > 0) {
		return c.ErrCorrupt
	}
	if len(q.ProbeBlockSizes) > 0 {
		return x.probeBlocks()
	}
	if st.Report.Summary.BlockProbe != nil || len(st.Report.BlockSizes) > 0 {
		return c.ErrCorrupt
	}
	if q.ProbeBackups {
		return x.probeBackups()
	}
	if q.InspectMD {
		return x.finishMD()
	}
	if q.InspectLVM {
		return x.finishLVM()
	}
	if q.InspectDirectories || q.InodeInspection() {
		return x.finishMetadataInspection()
	}
	if q.InspectAllocation.Valid() {
		return x.finishAllocation()
	}
	if layoutReportOnly(st) {
		if q.FromIndex != "" && st.Plan.HasCarvers() {
			return c.ErrIdentity
		}
		if len(st.Report.Candidates) != 0 || len(st.Report.Receipts) != 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" {
			return c.ErrCorrupt
		}
		if q.FindVolumes {
			if err := x.findVolumes(); err != nil {
				return err
			}
		}
		if e := x.ctx.Err(); e != nil {
			return e
		}
		if e := x.file.Check(); e != nil {
			return e
		}
		st.Phase = "done"
		s.Status = "completed"
		if st.Report.Layout.Status != "consistent" || len(st.Markers.Gaps) > 0 {
			s.Status = "partial"
		}
		return x.save("done")
	}
	q.Read = x.view.Descriptor().Read
	drivers, filesystems, _, err := x.registry.ResolveWithRules(q.Drivers, q.Rules)
	if err != nil {
		return err
	}
	if q.RawBlockSize > 0 && len(q.Drivers) == 0 {
		drivers = nil
	}
	if _, err = driver.SelectMethods(filesystems, q.Methods); err != nil {
		return err
	}
	if err = driver.BindLeafEvidence(filesystems, q); err != nil {
		return err
	}
	if err = driver.BindPrior(filesystems, q); err != nil {
		return err
	}
	current, err := x.registry.BindCurrent(filesystems, q)
	if err != nil {
		return err
	}
	if err = driver.BindTarget(filesystems, q); err != nil {
		return err
	}
	if err = driver.BindReplay(filesystems, q); err != nil {
		return err
	}
	expected := st.Plan.CurrentFilesystem
	if (expected == nil) != (current == nil) || current != nil && *expected != *current {
		return c.ErrIdentity
	}
	if q.ListOnly {
		return x.selectObjects(filesystems)
	}
	if q.RefreshIndex != "" && x.refresh == nil {
		if err = x.bindRefresh(); err != nil {
			return err
		}
	}
	if q.FromIndex != "" && len(drivers) != 0 && s.ReusedIndex == "" {
		if err = x.loadDiscovery(q, drivers); err != nil {
			return err
		}
	}
	if q.ScanWithHash {
		if err = x.commitDiscovery(); err != nil {
			return err
		}
	}
	if err = x.scanWithBudget(q, drivers); err != nil {
		return err
	}
	if st.Phase != "filesystem" {
		if err = x.carveSpace(filesystems, true); err != nil {
			return err
		}
	}
	if st.Phase == "filesystem" {
		if (q.Selecting() || q.FromIndex != "") && len(drivers) == 0 {
			err = x.selectObjects(filesystems)
		} else {
			err = x.filesystems(filesystems)
		}
		if err != nil {
			return err
		}
		if err = x.carveSpace(filesystems, false); err != nil {
			return err
		}
		if err = checkDigests(q, &st.Report, false); err != nil {
			return err
		}
		if err = catalog.Correlate(&st.Report, false); err != nil {
			return err
		}
		if err = catalog.Containment(&st.Report, q.OuterOnly); err != nil {
			return err
		}
		if st.Plan.IndexedSelection() {
			if err = catalog.IndexedDelivery(st.Plan, &st.Report, false); err != nil {
				return err
			}
		}
		st.Phase = "streams"
	}
	if st.Phase == "streams" {
		if err := x.streams(); err != nil {
			return err
		}
		st.Phase = "export"
		s.Status = "exporting"
		if q.ReportOnly {
			s.Status = "reviewing"
		}
		if e := x.save("validated"); e != nil {
			return e
		}
	}
	if st.Phase != "export" && st.Phase != "done" {
		return c.ErrCorrupt
	}
	if err := x.file.Check(); err != nil {
		return err
	}
	if err := x.publish(); err != nil {
		return err
	}
	if err := x.file.Check(); err != nil {
		return err
	}
	if err := x.ctx.Err(); err != nil {
		return err
	}
	st.Phase = "done"
	s.Status = "completed"
	for _, a := range st.Report.Attachments {
		if a.Missing || len(a.Gaps) > 0 {
			s.Status = "partial"
		}
	}
	for _, progress := range st.Report.Filesystems {
		if progress.Status == "unsupported" || progress.Status == "partial" || len(progress.Issues) > 0 {
			s.Status = "partial"
		}
	}
	for _, item := range st.Report.Candidates {
		if item.CarveSpace != nil && (item.CarveSpace.State == "unknown" || item.CarveSpace.State == "conflict") {
			s.Status = "partial"
		}
		if item.Grade == "partial" || item.File != nil && (item.Grade == "unverified" || item.Grade == "hypothesis") {
			s.Status = "partial"
		}
	}
	if s.CopyLimit != nil && s.CopyLimit.OmittedBytes > 0 {
		s.Status = "partial"
	}
	if st.Report.RawFragments != nil && st.Report.RawFragments.MissingBytes > 0 {
		s.Status = "partial"
	}
	if s.FreeScan != nil && s.FreeScan.Unknown > 0 || len(s.UnmatchedSHA256) > 0 || len(s.AmbiguousObjects) > 0 || len(s.Unmatched) != 0 || s.Conflicts > 0 || len(s.Gaps) > 0 || st.Report.Layout != nil && st.Report.Layout.Status != "consistent" {
		s.Status = "partial"
	}
	if q.SaveIndex {
		if e := x.finishIndex(); e != nil {
			return e
		}
	}
	return x.save("done")
}

func (x *run) publish() error {
	st := x.state
	p := st.Plan
	p.View = x.view.Descriptor()
	if err := verifyHypotheses(p.Request, &st.Report); err != nil {
		return err
	}
	if err := verifySelection(p, &st.Report); err != nil {
		return err
	}
	if err := checkDigests(p.Request, &st.Report, true); err != nil {
		return err
	}
	if err := catalog.Correlate(&st.Report, true); err != nil {
		return err
	}
	if err := catalog.Containment(&st.Report, p.Request.OuterOnly); err != nil {
		return err
	}
	if e := x.verifyStreams(true); e != nil {
		return e
	}
	var parts []export.Part
	for _, candidate := range st.Report.Candidates {
		if candidate.SelectionExcluded {
			continue
		}
		more, err := export.Parts(p, candidate, x.view)
		if err != nil {
			return err
		}
		if candidate.NestedReportOnly {
			if !p.Request.OuterOnly || len(more) != 1 || candidate.File != nil || candidate.ContainedBy == "" {
				return c.ErrCorrupt
			}
			continue
		}
		if pair := candidate.Correlation; pair != nil && pair.DeliverVia != "" && pair.DeliverVia != candidate.ID {
			// The peer still passes export.Parts with its own independent
			// proof. A correlation can suppress a duplicate, never grant access.
			if candidate.File != nil || len(more) != 1 || more[0].Logical.Length != candidate.Region.Length {
				return c.ErrCorrupt
			}
			continue
		}
		parts = append(parts, more...)
	}
	parts, err := x.limitCopy(parts)
	if err != nil {
		return err
	}
	ordinary := len(parts)
	parts, receipts, err := x.withRaw(parts)
	if err != nil {
		return err
	}
	direct := len(parts)
	parts, receipts, err = x.withTrim(parts, receipts, ordinary)
	if err != nil {
		return err
	}
	if len(parts) < len(receipts) {
		return c.ErrCorrupt
	}
	if p.Request.ReportOnly {
		return x.preview(parts, ordinary, direct)
	}
	if len(parts) == 0 {
		if st.Batch != nil || st.Pending != nil || st.Cleanup != "" || st.Staging != nil {
			return c.ErrCorrupt
		}
		return nil
	}
	if p.Placement != "" {
		if e := x.file.Check(); e != nil {
			return e
		}
	}
	root, err := source.OpenRoot(p.Request.Output, p.OutputObject)
	if err != nil {
		return err
	}
	defer root.Close()
	folder := job.Folder(p.ID)
	dir, err := source.Subdir(root, folder, st.Pending == nil && st.Staging == nil && st.Batch == nil && len(receipts) == 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = safefs.SyncDir(root); err != nil {
		return err
	}
	// From this point the catalog and markers are fixed and ordinary
	// receipts are only ever appended. End the writer before the final
	// checkpoint, including on error.
	x.pages = x.store.BeginPublication(st)
	defer func() { x.pages = nil }()
	for i, part := range parts {
		if err = x.ctx.Err(); err != nil {
			return err
		}
		if err = x.file.Check(); err != nil {
			return err
		}
		if i < len(receipts) {
			rec := receipts[i]
			if !matches(part, rec) || !rec.Verified {
				return c.ErrCorrupt
			}
			if err = export.Verify(x.ctx, dir, rec.File, rec); err != nil {
				return fmt.Errorf("%w: receipt %s: %w", c.ErrConflict, rec.File, err)
			}
			if i == len(receipts)-1 && st.Cleanup != "" {
				if err = x.cleanup(dir, rec); err != nil {
					return err
				}
			}
			continue
		}
		if st.Phase == "done" {
			return c.ErrCorrupt
		}
		if i == len(receipts) && st.Batch != nil {
			if err := x.reopenBatch(dir, parts[:ordinary], i); err != nil {
				return err
			}
		}
		if cap := p.Request.Budget.WriteBytes; cap > 0 && part.Logical.Length > cap-st.Report.Summary.Written {
			return limitWrite
		}
		if st.Pending == nil {
			var remaining []export.Part
			if i < ordinary {
				remaining = parts[i:ordinary]
			}
			if err := x.stageNext(dir, part, remaining); err != nil {
				return err
			}
		}
		pending := st.Pending
		if !matches(part, pending.Receipt) || pending.Receipt.Verified {
			return c.ErrCorrupt
		}
		if err = x.ctx.Err(); err != nil {
			return err
		}
		if err = export.Publish(x.ctx, dir, pending); err != nil {
			return err
		}
		if err = x.event("published"); err != nil {
			return err
		}
		r := pending.Receipt
		if err = export.Verify(x.ctx, dir, r.File, r); err != nil {
			return err
		}
		if err = x.file.Check(); err != nil {
			return err
		}
		r.Verified = true
		if i >= direct {
			st.Report.Trimmed = append(st.Report.Trimmed, r)
			st.Report.Summary.TrimFiles++
			st.Report.Summary.TrimWritten += r.Logical.Length
		} else if i >= ordinary {
			a := st.Report.RawFragments
			a.Receipts = append(a.Receipts, r)
			st.Report.Summary.RawFiles++
			st.Report.Summary.RawWritten += r.Logical.Length
		} else {
			st.Report.Receipts = append(st.Report.Receipts, r)
		}
		st.Report.Summary.Written += r.Logical.Length
		if r.AssumedZero > 0 {
			st.Report.Summary.Hypotheses++
			st.Report.Summary.AssumedZero += r.AssumedZero
		}
		st.Cleanup = pending.Temp
		st.Pending = nil
		if err = x.save("receipt"); err != nil {
			return err
		}
		if err = x.cleanup(dir, r); err != nil {
			return err
		}
	}
	if st.Batch != nil || st.Pending != nil || st.Cleanup != "" || st.Staging != nil {
		return c.ErrCorrupt
	}
	return nil
}
func matches(a export.Part, r c.Receipt) bool {
	return r.LimitedFrom == a.LimitedFrom && r.AssumedZero == a.AssumedZero && r.CandidateID == a.ID && r.File == a.Name && r.Logical == a.Logical && job.ValidID(r.SHA256) && (a.Expected == "" || a.Expected == r.SHA256)
}

func (x *run) cleanup(dir *os.Root, r c.Receipt) error {
	name := x.state.Cleanup
	if !safefs.Name(name) || !strings.HasPrefix(name, ".dre-") || !strings.HasSuffix(name, ".tmp") {
		return c.ErrUnsafe
	}
	tmp, e := dir.Lstat(name)
	if e == nil {
		dst, e := dir.Lstat(r.File)
		if e != nil {
			return e
		}
		if !os.SameFile(tmp, dst) || !tmp.Mode().IsRegular() {
			return c.ErrConflict
		}
		if e = dir.Remove(name); e != nil {
			return e
		}
		if e = safefs.SyncDir(dir); e != nil {
			return e
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	x.state.Cleanup = ""
	return nil
}

func Query(work, id string) (c.Report, error) {
	st, err := ReadCheckpoint(work, id)
	if err != nil {
		return c.Report{}, err
	}
	return st.Report, nil
}

// ReadCheckpoint reads only a committed job record. No path from that
// record is opened, even if its original image is no longer available.
func ReadCheckpoint(work, id string) (*job.State, error) {
	return ReadSnapshot(work, id, nil)
}

// ReadSnapshot binds pagination and counters to the same atomic job load.
func ReadSnapshot(work, id string, digest *string) (*job.State, error) {
	dir, object, err := source.Directory(work)
	if err != nil {
		return nil, err
	}
	s, err := job.Open(dir, object, id, false, false)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	st, err := s.LoadWithDigest(id, digest)
	if err != nil {
		return nil, err
	}
	if st.Plan.Request.Work != dir || st.Plan.WorkObject != object {
		return nil, c.ErrIdentity
	}
	return st, nil
}
