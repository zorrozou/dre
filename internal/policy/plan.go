// Package policy normalizes the authorization boundary before content is read.
package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/zorrozou/dre/internal/carve/raw"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/layout/graph"
	"github.com/zorrozou/dre/internal/layout/lvm2"
	"github.com/zorrozou/dre/internal/layout/md"
	"github.com/zorrozou/dre/internal/layout/qcow2"
	"github.com/zorrozou/dre/internal/layout/ubi"
	"github.com/zorrozou/dre/internal/source"
	"github.com/zorrozou/dre/pkg/flash"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/usage"
	"io/fs"
	"slices"
	"strings"
)

const MaxCandidates = 100000
const DefaultCandidates = 4096

const priorExpansionVersion = "prior-expansion/1"

// PriorExpansionBound is evaluated on the current approved plan. The
// old index does not decide whether to enforce a discovery constraint.
func PriorExpansionBound(p c.PlanSpec) bool {
	return p.Request.PriorBlockSize > 0 && slices.Contains(strings.Split(p.Algorithm, "+"), priorExpansionVersion)
}

// ReportVersion must stay last when rebuilding a compatible file index.
const ReportVersion = "+report-only/1"

func Plan(q c.Request) (c.PlanSpec, error) { return PlanWith(driver.Registry{}, q) }
func PlanWith(reg driver.Registry, q c.Request) (c.PlanSpec, error) {
	var p c.PlanSpec
	var err error
	var root content.View
	var length int64
	if q.RefreshIndex != "" {
		if q.FromIndex != "" {
			return p, fmt.Errorf("%w: refresh-index and from-index are mutually exclusive", c.ErrGrant)
		}
		q.SaveIndex, q.TrackBatches = true, true
	}
	if q.PriorFile != nil {
		prior, span, e := usage.NormalizePrior(*q.PriorFile)
		if e != nil {
			return p, e
		}
		if q.InspectAllocation != (c.Span{}) && q.InspectAllocation != span {
			return p, c.ErrRange
		}
		q.PriorFile = &prior
		q.InspectAllocation = span
		q.AllocationHistory = true
	}
	if q.InspectAllocation != (c.Span{}) {
		if !q.InspectAllocation.Valid() {
			return p, c.ErrRange
		}
		if q.InspectMD || q.InspectLVM || q.LayoutOnly || q.FindVolumes || q.OuterOnly || q.Directory != "" || q.AllowPartial || q.IncludeLive || len(q.Drivers) != 1 {
			return p, fmt.Errorf("%w: allocation inspection requires exactly one driver and no recovery", c.ErrGrant)
		}
		if q.AllocationBins != 0 && (q.AllocationBins < 1 || q.AllocationBins > 256 || q.AllocationHistory || q.PriorFile != nil || int64(q.AllocationBins) > q.InspectAllocation.Length) {
			return p, fmt.Errorf("%w: allocation bins require a current query and a nonempty interval per bin", c.ErrRange)
		}
		if q.AllocationMember == "" {
			q.AllocationMember = "data"
		}
	} else if q.AllocationBins != 0 || q.AllocationHistory || q.AllocationMember != "" {
		return p, fmt.Errorf("%w: allocation options require an allocation query", c.ErrGrant)
	}
	if q.MemberPartitions && !q.InspectMD && !q.InspectLVM {
		return p, fmt.Errorf("%w: member partitions require MD or LVM inspection", c.ErrGrant)
	}
	if q.InspectMD && q.InspectLVM || (q.LVMHistory || q.LVMBackup != "") && !q.InspectLVM {
		return p, fmt.Errorf("%w: select one inspection, history requires LVM2", c.ErrGrant)
	}
	if q.InspectMD || q.InspectLVM {
		if e := inventoryRequest(&q); e != nil {
			return p, e
		}
	}
	if q.Storage != nil && (q.Source != "" || q.Device) {
		return p, fmt.Errorf("%w: choose one source or a storage graph", c.ErrGrant)
	}
	if q.PreviewBudget < 0 || q.PreviewBudget > c.MaxPreviewBudget {
		return p, c.ErrRange
	}
	if q.PreviewBudget > 0 && !q.ReportOnly {
		return p, fmt.Errorf("%w: preview budget requires report-only", c.ErrGrant)
	}
	if q.Jobs < 0 || q.Jobs > c.MaxExportWorkers {
		return p, fmt.Errorf("%w: jobs must be 1 to 32", c.ErrRange)
	}
	if q.Jobs != 0 && (q.LayoutOnly || q.InspectDirectories || q.InspectAllocation.Valid() || q.InspectMD || q.InspectLVM || q.FindVolumes || q.ProbeBackups || len(q.ProbeBlockSizes) != 0) {
		return p, fmt.Errorf("%w: jobs requires a recovery plan", c.ErrGrant)
	}
	if q.JoinFragments && !q.ValidJoinScope() {
		return p, fmt.Errorf("%w: join-fragments requires --allow-partial on ordinary content without raw blocks, exact-file matching or zero hypotheses", c.ErrGrant)
	}
	if q.Budget.PayloadBytes < 0 || q.Budget.PayloadBytes > 0 && !q.CopyToLimit {
		return p, fmt.Errorf("%w: positive --max-payload requires --copy-to-limit", c.ErrGrant)
	}
	if q.CopyToLimit && !q.ValidCopyScope() {
		return p, fmt.Errorf("%w: copy-to-limit requires --allow-partial, positive --max-write or --max-payload, and ordinary content recovery without exact-file requirements, raw blocks, trim or zero hypotheses", c.ErrGrant)
	}
	if q.Trim && (q.ListOnly || q.InspectMD || q.InspectLVM || q.LayoutOnly || q.FindVolumes || q.InspectDirectories || q.InspectAllocation.Valid() || q.ProbeBackups || len(q.ProbeBlockSizes) != 0) {
		return p, fmt.Errorf("%w: trimmed copies require a content recovery plan", c.ErrGrant)
	}
	if q.ReportOnly && (q.Output != "" || !q.CopyToLimit && q.Budget.WriteBytes != 0 || q.ListOnly || q.InspectMD || q.InspectLVM || q.LayoutOnly || q.FindVolumes || q.InspectDirectories || q.InspectAllocation.Valid() || q.ProbeBackups || len(q.ProbeBlockSizes) != 0) {
		return p, fmt.Errorf("%w: report-only excludes output, listing, inspection and write budgets other than explicit copy-to-limit simulation", c.ErrGrant)
	}
	q.Work, p.WorkObject, err = source.Directory(q.Work)
	if err != nil {
		return c.PlanSpec{}, err
	}
	if q.Output != "" || !q.InodeInspection() && !q.ReportOnly && !q.ListOnly && !q.ProbeBackups && len(q.ProbeBlockSizes) == 0 {
		if q.Output == "" {
			return p, c.ErrUnsafe
		}
		q.Output, p.OutputObject, err = source.Directory(q.Output)
		if err != nil {
			return c.PlanSpec{}, err
		}
		if source.Inside(q.Work, q.Output) || source.Inside(q.Output, q.Work) || p.WorkObject == p.OutputObject {
			return c.PlanSpec{}, fmt.Errorf("%w: separate image, job root and output root required", c.ErrUnsafe)
		}
	}
	if q.Directory != "" && (len(q.Directory) > 4096 || !fs.ValidPath(q.Directory) || q.Directory == "." || strings.ContainsAny(q.Directory, "\\:\x00")) {
		return c.PlanSpec{}, c.ErrUnsafe
	}
	if q.Storage == nil {
		p.Origin, err = source.InputMetadata(q.Source, q.Device)
		if err != nil {
			return c.PlanSpec{}, err
		}
		q.Source = p.Origin.Path
		if source.Inside(q.Work, q.Source) || q.Output != "" && source.Inside(q.Output, q.Source) {
			return c.PlanSpec{}, c.ErrUnsafe
		}
		length = p.Origin.Size
	} else {
		var result graph.Result
		q.Storage, p.Origins, result, err = graph.Prepare(q.Storage, q.Work, q.Output)
		if err != nil {
			return c.PlanSpec{}, err
		}
		p.Views = result.Descriptors
		root = result.Target
		length = root.Descriptor().Read.Length
	}
	if q.Paced() {
		q.MemberReadRates = slices.Clone(q.MemberReadRates)
		slices.SortFunc(q.MemberReadRates, func(a, b c.MemberReadRate) int { return strings.Compare(a.ID, b.ID) })
		if _, e := ReadRates(q, p.Origin, p.Origins); e != nil {
			return p, e
		}
	}
	if q.LVMBackup != "" {
		if q.Storage == nil || q.MemberPartitions && len(q.Storage.Attachments) == 0 {
			return p, c.ErrGrant
		}
		match := q.Storage.Target == q.LVMBackup
		for _, port := range q.Storage.Attachments {
			if port.View == q.LVMBackup {
				match = true
			}
		}
		if !match {
			return p, fmt.Errorf("%w: LVM backup must be an authorized view ID", c.ErrGrant)
		}
	}
	if q.Read.Length == 0 && q.Read.Offset >= 0 && q.Read.Offset < length {
		q.Read.Length = length - q.Read.Offset
	}
	if !(c.Span{Length: length}).Contains(q.Read) {
		return c.PlanSpec{}, c.ErrRange
	}
	q.Gaps, err = content.Normalize(q.Read, q.Gaps)
	if err != nil {
		return c.PlanSpec{}, err
	}
	if len(q.Gaps) > 4096 {
		return c.PlanSpec{}, c.ErrRange
	}
	if q.FindVolumes {
		q.LayoutOnly = true
		if len(q.Drivers) == 0 {
			q.Drivers = reg.Locators()
		}
		if len(q.Drivers) == 0 {
			return p, fmt.Errorf("%w: no volume locators", c.ErrGrant)
		}
	}
	if err = memberSectors(&q, p.Origins); err != nil {
		return p, err
	}
	if q.Device && (q.LayoutOnly || q.Partition != 0 || q.MemberPartitions) {
		sector := p.Origin.Block.Logical
		if q.SectorSize != 0 && q.SectorSize != sector {
			return p, fmt.Errorf("%w: logical sector differs from device", c.ErrGrant)
		}
		q.SectorSize = sector
	}
	if q.Partition < 0 || q.Partition > 16384 || q.SectorSize != 0 && q.SectorSize != 512 && q.SectorSize != 4096 {
		return p, c.ErrRange
	}
	if q.SectorSize != 0 && !q.LayoutOnly && q.Partition == 0 && !q.MemberPartitions {
		return p, fmt.Errorf("%w: sector size needs a layout request or partition", c.ErrGrant)
	}
	if q.LayoutOnly && (q.OuterOnly || q.Partition != 0 || !q.FindVolumes && len(q.Drivers) != 0 || q.Directory != "" || q.AllowPartial || q.IncludeLive) {
		return p, fmt.Errorf("%w: layout inspection cannot select recovery", c.ErrGrant)
	}
	if (len(q.Rules) > 0 || len(q.StreamRules) > 0) && (q.ListOnly || q.InspectDirectories || q.LayoutOnly || q.FindVolumes || q.InspectMD || q.InspectLVM || q.InspectAllocation.Valid() || q.ProbeBackups || len(q.ProbeBlockSizes) != 0) {
		return p, fmt.Errorf("%w: custom signatures require a recovery or report request", c.ErrGrant)
	}
	drivers, filesystems, rules, err := reg.ResolveWithRules(q.Drivers, q.Rules)
	if err != nil {
		return c.PlanSpec{}, err
	}
	q.Rules = rules
	if q.TrackBatches {
		if q.ScanWithHash && q.RefreshIndex != "" && q.Read.Length > c.MaxStreamRegion*c.MaxIndexedRegions {
			return p, fmt.Errorf("%w: above 2 TiB use refresh-index without scan-with-hash", c.ErrRange)
		}
		if !q.SaveIndex || q.FromIndex != "" || q.Partition != 0 || len(filesystems) != 0 || q.CarveFilter != nil || q.Budget.ScanSeconds != 0 {
			return p, fmt.Errorf("%w: track-batches requires a full standalone signature index without a scan timer", c.ErrGrant)
		}
		p.BatchRules, err = driver.BatchRules(drivers, rules)
		if err != nil {
			return p, err
		}
	}
	var streamDrivers []driver.Driver
	if len(q.StreamFormats) > 0 || len(q.StreamRules) > 0 {
		streamDrivers, q.StreamRules, err = reg.StreamDrivers(q.StreamFormats, q.StreamRules)
		if err != nil {
			return p, err
		}
		if err = driver.SameRuleNames(q.Rules, q.StreamRules); err != nil {
			return p, err
		}
		q.StreamFormats = nil
		for _, d := range streamDrivers {
			q.StreamFormats = append(q.StreamFormats, d.Name)
		}
	} else {
		q.StreamFormats = nil
		q.StreamRules = nil
	}
	if q.InodeMap && len(q.InspectInodes) == 0 {
		return p, fmt.Errorf("%w: inode mapping requires record numbers", c.ErrGrant)
	}
	if q.InodeDetails && len(q.InspectInodes) == 0 {
		return p, fmt.Errorf("%w: inode details require record numbers", c.ErrGrant)
	}
	if q.IncludeLiveDirectories && (!q.InspectDirectories || q.IncludeLive) {
		return p, fmt.Errorf("%w: live directory names require a separate directory inspection without include-live", c.ErrGrant)
	}
	if q.DirectoryFileHistory && !q.DirectoryHistory {
		return p, fmt.Errorf("%w: file-name history requires directory history", c.ErrGrant)
	}
	if q.DirectoryHistory && !q.InspectDirectories {
		return p, fmt.Errorf("%w: directory history requires a directory inspection", c.ErrGrant)
	}
	if q.InspectDirectories || q.InodeInspection() {
		if q.InodeInspection() {
			if q.Output != "" || q.InspectDirectories || q.ReportOnly || q.PortableNames || q.JoinFragments || q.Jobs != 0 || q.Trim || q.CopyToLimit || q.NoDedup || q.FreeCarvesOnly || len(q.Rules) != 0 || len(q.StreamRules) != 0 || q.Budget.WriteBytes != 0 || q.IncludeLive && len(q.InspectInodes) == 0 {
				return p, fmt.Errorf("%w: inode inspection only permits metadata", c.ErrGrant)
			}
			if len(q.InspectInodes) > c.MaxInodeRequests || q.Budget.Candidates > 0 && len(q.InspectInodes) > q.Budget.Candidates {
				return p, c.ErrBudget
			}
			q.InspectInodes = slices.Clone(q.InspectInodes)
			slices.Sort(q.InspectInodes)
			for i, n := range q.InspectInodes {
				if n == 0 || i > 0 && n == q.InspectInodes[i-1] {
					return p, c.ErrRange
				}
			}
		}
		if len(q.Drivers) != 1 || len(filesystems) != 1 || len(drivers) != 0 || len(graph.Companions(root)) != 0 ||
			q.RawBlockSize != 0 || q.InspectAllocation != (c.Span{}) || q.InspectMD || q.InspectLVM || q.LayoutOnly || q.FindVolumes ||
			q.OuterOnly || q.Directory != "" || q.AllowPartial || q.ListOnly || q.SaveIndex || q.FromIndex != "" ||
			q.Selecting() || len(q.MatchSHA256) != 0 || len(q.Methods) != 0 && (!q.InspectDirectories || q.InodeInspection() || q.DirectoryHistory || len(q.Methods) != 1) || len(q.StreamFormats) != 0 || q.ExpectedFile != nil ||
			q.PriorVolume != "" || q.PriorChain != nil || q.PriorBlockSize != 0 || q.CurrentDriver != "" || q.ProbeBackups || len(q.ProbeBlockSizes) != 0 {
			return p, fmt.Errorf("%w: inspection needs a separate metadata grant and exactly one filesystem", c.ErrGrant)
		}
		if _, ok := filesystems[0].Driver.(f.DirectoryFileHistorian); q.DirectoryFileHistory && !ok {
			return p, fmt.Errorf("%w: driver does not inspect historical file names", c.ErrGrant)
		}
		if _, ok := filesystems[0].Driver.(f.DirectoryHistorian); q.DirectoryHistory && !ok {
			return p, fmt.Errorf("%w: driver does not inspect directory history", c.ErrGrant)
		}
		if q.InodeInspection() {
			if q.InodeDetails {
				d, ok := filesystems[0].Driver.(f.InodeDetailInspector)
				if !ok || !d.SupportsInodeDetails() {
					return p, fmt.Errorf("%w: driver does not inspect record details", c.ErrGrant)
				}
			}
			if q.InodeMap {
				m, ok := filesystems[0].Driver.(f.InodeMapInspector)
				if !ok || !m.SupportsInodeMap() {
					return p, fmt.Errorf("%w: driver does not inspect record mappings", c.ErrGrant)
				}
			}
			if _, ok := filesystems[0].Driver.(f.InodeInspector); !ok {
				return p, fmt.Errorf("%w: driver does not inspect inodes", c.ErrGrant)
			}
		}
	}
	if q.Budget.ScanSeconds < 0 || q.Budget.ScanSeconds > int64((1<<63-1)/1_000_000_000) {
		return p, fmt.Errorf("%w: invalid scan duration", c.ErrRange)
	}
	if q.ScanWorkers < 0 || q.ScanWorkers > c.MaxScanWorkers {
		return p, fmt.Errorf("%w: invalid scan worker count", c.ErrRange)
	}
	if q.ScanShards < 0 || q.ScanShards > c.MaxScanShards {
		return p, fmt.Errorf("%w: invalid scan shard count", c.ErrRange)
	}
	if q.ScanShards == 1 {
		q.ScanShards = 0
	}
	if q.ScanShards > 0 && (q.ScanWithHash || q.FromIndex != "") {
		return p, fmt.Errorf("%w: scan shards require a separate discovery pass", c.ErrGrant)
	}
	if q.ScanWorkers == 1 {
		q.ScanWorkers = 0
	}
	if q.ScanWorkers > 0 || q.ScanShards > 0 {
		found := false
		for _, d := range drivers {
			if d.Blocks == nil {
				found = true
				break
			}
		}
		if !found {
			return p, fmt.Errorf("%w: parallel search needs at least one signature driver", c.ErrGrant)
		}
	}
	if q.ScanWithHash {
		f := q.CarveFilter
		restricted := f != nil && (f.From != 0 || f.To != 0 || f.Limit != 0)
		if q.Budget.ScanSeconds != 0 || restricted || q.FromIndex != "" || len(q.MemberSHA256) > 0 {
			return p, fmt.Errorf("%w: scan-with-hash requires whole-view discovery without a scan timer, from-index or expected member digest", c.ErrGrant)
		}

	}
	if q.ScanWithHash || q.ScanWorkers > 0 && !q.ScanConfirmedFree || q.ScanShards > 0 || q.CarveFilter != nil || q.Budget.ScanSeconds > 0 {
		if len(drivers) == 0 || len(filesystems) != 0 || q.RawBlockSize != 0 || q.LayoutOnly || q.FindVolumes || q.InspectMD || q.InspectLVM || q.ListOnly ||
			q.InspectDirectories || q.InspectAllocation.Valid() || len(q.ProbeBlockSizes) > 0 || q.ProbeBackups {
			return p, fmt.Errorf("%w: scan combination, block, size, worker and time controls are for standalone carving only", c.ErrGrant)
		}
	}
	if q.CarveFilter != nil {
		f := *q.CarveFilter
		if f.MinConfidence != nil {
			score := *f.MinConfidence
			f.MinConfidence = &score
		}
		if f.BlockSize == 0 {
			f.BlockSize = 4096
		}
		q.CarveFilter = &f
		if _, err = f.Starts(q.Read); err != nil {
			return p, err
		}
	}
	drivers, err = rawDrivers(q, drivers, filesystems)
	if err != nil {
		return p, err
	}
	if err = normalizeProbe(&q, filesystems, len(drivers), len(graph.Companions(root)) != 0); err != nil {
		return p, err
	}
	if _, _, err = graph.CaptureManifest(q); err != nil {
		return c.PlanSpec{}, err
	}
	if err = normalizeMemberDigests(&q, root); err != nil {
		return p, err
	}
	if err = normalizeTarget(&q, len(drivers), filesystems); err != nil {
		return p, err
	}
	if err = normalizeSelection(&q, drivers, filesystems); err != nil {
		return p, err
	}
	if len(q.StreamFormats) > 0 {
		if len(filesystems) == 0 || q.ListOnly || q.InspectAllocation.Valid() || q.LayoutOnly || q.FindVolumes || q.InspectMD || q.InspectLVM {
			return p, fmt.Errorf("%w: stream checks require filesystem recovery", c.ErrGrant)
		}
	}
	if len(q.Methods) != 0 {
		if q.LayoutOnly || q.InspectMD || q.InspectLVM || q.InspectAllocation.Valid() && (len(q.Methods) != 1 || q.AllocationHistory || q.PriorFile != nil) {
			return p, c.ErrGrant
		}
		q.Methods, err = driver.SelectMethods(filesystems, q.Methods)
		if err != nil {
			return p, err
		}
		if !q.IncludeLive {
			for _, entry := range filesystems {
				if cfg, ok := entry.Driver.(interface{ RequiresLiveGrant() bool }); ok && cfg.RequiresLiveGrant() {
					return p, fmt.Errorf("%w: %s method requires explicit live selection", c.ErrGrant, entry.Spec.Name)
				}
			}
		}
	}
	if q.InspectDirectories {
		inspector, ok := f.ForDirectoryInspection(filesystems[0].Driver, len(q.Methods) > 0)
		if _, supported := inspector.(f.DirectoryParentInspector); q.IncludeLiveDirectories && !supported {
			return p, fmt.Errorf("%w: inspector does not support live directory names separately", c.ErrGrant)
		}
		if !ok {
			return p, fmt.Errorf("%w: driver does not inspect directories", c.ErrGrant)
		}
	}
	for _, entry := range filesystems {
		if ext, ok := entry.Driver.(f.UntrackedDirectoryMethod); ok && (!ext.UntrackedDirectoryNames() || !q.InspectDirectories || len(q.Methods) != 1 || q.DirectoryHistory) {
			return p, fmt.Errorf("%w: untracked names require a separate directory inspection", c.ErrGrant)
		}
		if _, only := entry.Driver.(usage.CarveGuard); only && (!q.FreeCarvesOnly || len(q.Methods) != 1 || q.IncludeLive || len(q.ObjectIDs) != 0 || q.Directory != "" || q.ExpectedFile != nil || q.ReplayAt != "" || len(q.StreamFormats) > 0) {
			return p, fmt.Errorf("%w: method supplies only exclusions for free-carves-only", c.ErrGrant)
		}
	}
	if q.InspectAllocation.Valid() {
		if len(filesystems) != 1 || len(drivers) != 0 {
			return p, c.ErrGrant
		}
		fs, ok := usage.ForInspection(filesystems[0].Driver, len(q.Methods) > 0)
		if !ok {
			return p, fmt.Errorf("%w: driver does not report allocation", c.ErrGrant)
		}
		if _, ok := fs.(usage.Historian); q.AllocationHistory && !ok {
			return p, fmt.Errorf("%w: no allocation history provider", c.ErrGrant)
		}
		var size int64
		role := "data"
		if q.AllocationMember == "data" {
			size = q.Read.Length
		} else {
			for _, port := range graph.Companions(root) {
				if port.ID == q.AllocationMember && port.Input.Descriptor().Kind != "missing" {
					size = port.Input.Descriptor().Read.Length
					role = port.Role
				}
			}
		}
		if scope, ok := fs.(usage.MemberScope); ok && !scope.AcceptAllocation(f.Slot{ID: q.AllocationMember, Role: role, Size: size, Missing: size <= 0}) {
			return p, fmt.Errorf("%w: driver does not describe allocation on this member", c.ErrGrant)
		}
		if !(c.Span{Length: size}).Contains(q.InspectAllocation) {
			return p, c.ErrRange
		}
	}
	// Validate the original method and any further binding against
	// the same member descriptions. A binding can narrow which member
	// sets are accepted without changing the driver's MultiDevice type.
	var slots []f.Slot
	if ports := graph.Companions(root); !q.InspectMD && !q.InspectLVM && (len(ports) > 0 || len(filesystems) > 0 && !q.LayoutOnly && q.Partition == 0) {
		if len(ports) > 0 && (q.LayoutOnly || q.Partition != 0 || len(drivers) > 0 || len(filesystems) == 0) {
			return p, fmt.Errorf("%w: independent members require filesystem drivers only", c.ErrGrant)
		}
		slots = []f.Slot{{ID: "data", Role: "data", Size: q.Read.Length}}
		for _, port := range ports {
			d := port.Input.Descriptor()
			slots = append(slots, f.Slot{ID: port.ID, Role: port.Role, Size: d.Read.Length, Missing: d.Kind == "missing"})
		}
		if err = validateMembers(filesystems, slots); err != nil {
			return p, err
		}
	}
	if q.ScanConfirmedFree {
		if !q.FreeCarvesOnly || len(filesystems) != 1 || q.SaveIndex || q.FromIndex != "" || q.RefreshIndex != "" ||
			q.TrackBatches || q.ScanWithHash || q.ScanShards != 0 || q.CarveFilter != nil {
			return p, fmt.Errorf("%w: confirmed free search needs an ordered free-carves-only driver without indexes, hash discovery, shards or block selections", c.ErrGrant)
		}
		if _, ok := usage.ForFreeScan(filesystems[0].Driver, len(q.Methods)); !ok {
			return p, fmt.Errorf("%w: no complete ordered allocation for this scanner", c.ErrGrant)
		}
		for _, d := range drivers {
			if !d.SupportsFreeScan() {
				return p, fmt.Errorf("%w: %s requires unfiltered discovery", c.ErrGrant, d.Name)
			}
		}
	}
	if q.FreeCarvesOnly {
		if len(filesystems) != 1 || len(drivers) == 0 || q.ListOnly || q.LayoutOnly || q.FindVolumes || q.InspectMD || q.InspectLVM || q.ProbeBackups || len(q.ProbeBlockSizes) > 0 || q.RawBlockSize != 0 || q.InspectAllocation.Valid() || q.PriorVolume != "" || q.CurrentDriver != "" || q.PriorChain != nil {
			return p, fmt.Errorf("%w: free-carves-only needs one current filesystem and at least one carving driver", c.ErrGrant)
		}
		d, ok := filesystems[0].Driver.(usage.Provider)
		if !ok {
			return p, fmt.Errorf("%w: no allocation provider", c.ErrGrant)
		}
		if scope, ok := d.(usage.MemberScope); ok && !scope.AcceptAllocation(f.Slot{ID: "data", Role: "data", Size: q.Read.Length}) {
			return p, fmt.Errorf("%w: no data member allocation", c.ErrGrant)
		}
	}
	if q.OuterOnly && len(drivers) == 0 {
		return p, fmt.Errorf("%w: outer-only requires a carving driver", c.ErrGrant)
	}
	if q.FindVolumes && len(drivers) > 0 {
		return p, fmt.Errorf("%w: volume search requires filesystem drivers", c.ErrGrant)
	}
	if q.LayoutOnly || q.InspectMD || q.InspectLVM {
		drivers = nil
	}
	q.Drivers = nil
	for _, d := range drivers {
		q.Drivers = append(q.Drivers, d.Name)
	}
	for _, entry := range filesystems {
		if q.FindVolumes {
			l, ok := entry.Driver.(f.Locator)
			if !ok {
				return p, fmt.Errorf("%w: %s has no volume locator", c.ErrGrant, entry.Spec.Name)
			}
			anchor, err := driver.LocatorAnchor(entry.Spec, l)
			if err != nil {
				return p, err
			}
			p.Anchors = append(p.Anchors, anchor)
		}
		p.Filesystems = append(p.Filesystems, entry.Spec)
		q.Drivers = append(q.Drivers, entry.Spec.Name)
	}
	if q.MaxExpanded == 0 {
		q.MaxExpanded = 256 << 20
	}
	if q.MaxExpanded < 1 {
		return c.PlanSpec{}, c.ErrRange
	}
	if q.Window == 0 {
		q.Window = 1 << 20
	}
	if q.MaxRecord == 0 {
		q.MaxRecord = 256 << 20
	}
	if !q.Budget.ValidCheckpoint() {
		return c.PlanSpec{}, c.ErrRange
	}
	if q.Budget.Candidates == 0 {
		q.Budget.Candidates = DefaultCandidates
	}
	if q.Window < 1 || q.Window > 16<<20 || q.MaxRecord < 25 || q.Budget.Candidates < 1 || q.Budget.Candidates > MaxCandidates || q.Budget.ReadBytes < 0 || q.Budget.WriteBytes < 0 {
		return c.PlanSpec{}, c.ErrRange
	}
	if q.AllocationBins > q.Budget.Candidates {
		return p, c.ErrBudget
	}
	if err = driver.CarveOptions(&q); err != nil {
		return p, err
	}
	if err = q.NormalizeChain(); err != nil {
		return p, err
	}
	// A replay survey exposes only the validated journal window. It cannot
	// select objects, publish content or seed a filesystem index.
	survey := false
	for _, entry := range filesystems {
		if method, ok := entry.Driver.(f.ReplayCatalogDriver); ok && method.ReplayCatalogOnly() {
			survey = true
		}
	}
	if survey && (!q.ListOnly || len(filesystems) != 1 || len(drivers) != 0 || len(q.Methods) != 1 || q.IncludeLive ||
		q.Selecting() || q.Directory != "" || q.ExpectedFile != nil || q.ReplayAt != "" || q.SaveIndex || q.FromIndex != "" ||
		len(q.MatchSHA256) != 0 || q.InspectDirectories || q.InodeInspection() || q.FindVolumes || q.LayoutOnly || q.InspectMD || q.InspectLVM || q.InspectAllocation.Valid()) {
		return p, fmt.Errorf("%w: replay survey requires --list-only, one method and no file or index selection", c.ErrGrant)
	}
	if err = driver.BindLeafEvidence(filesystems, q); err != nil {
		return p, err
	}
	if err = driver.BindPrior(filesystems, q); err != nil {
		return p, err
	}
	p.CurrentFilesystem, err = reg.BindCurrent(filesystems, q)
	if err != nil {
		return p, err
	}
	if q.ExpectedFile != nil && q.ExpectedFile.Size > q.MaxRecord {
		return p, fmt.Errorf("%w: expected file exceeds max-record", c.ErrBudget)
	}
	if err = driver.BindTarget(filesystems, q); err != nil {
		return p, err
	}
	if q.ExpectedFile != nil && len(slots) > 0 {
		if err = validateMembers(filesystems, slots); err != nil {
			return p, err
		}
	}
	if err = driver.BindReplay(filesystems, q); err != nil {
		return p, err
	}
	if q.ReplayAt != "" && len(slots) > 0 {
		if err = validateMembers(filesystems, slots); err != nil {
			return p, err
		}
	}
	p.Request = q
	p.Schema = c.Schema
	p.Algorithm = c.Algorithm
	if survey {
		p.Algorithm += c.ReplayCatalogVersion
	}
	if q.Trim {
		if len(drivers)+len(filesystems) == 0 {
			return p, c.ErrGrant
		}
		p.Algorithm += "+trim-copy/1"
	}
	if q.RawBlockSize > 0 {
		p.Algorithm += "+" + raw.Version
	}
	if q.ExpectedFile != nil {
		p.Algorithm += "+expected-file/1"
	}
	if p.CurrentFilesystem != nil {
		p.Algorithm += "+prior-volume/1"
		if q.ExpectedFile != nil {
			p.Algorithm += "+initial-allocation/1"
		}
	}
	if q.ProbeBackups {
		p.Algorithm += "+backup-survey/1"
	}
	if len(q.ProbeBlockSizes) > 0 {
		if len(q.ProbeBlockFormats) > 0 {
			p.Algorithm += "+block-probe/2"
		} else {
			p.Algorithm += "+block-probe/1"
		}
	}
	if q.PriorBlockSize > 0 {
		p.Algorithm += "+prior-layout/2"
		if len(filesystems) == 1 && driver.UsesPriorExpansion(filesystems[0].Driver) {
			p.Algorithm += "+" + priorExpansionVersion
		}
		if q.PriorChain != nil {
			p.Algorithm += "+prior-chains/1"
		}
	}
	if len(streamDrivers) > 0 {
		p.Algorithm += "+filecheck/1"
		for _, d := range streamDrivers {
			revision := d.Revision
			if revision == "" {
				revision = c.Algorithm
			}
			p.Algorithm += "+stream-" + d.Name + "@" + revision
		}
	}
	for _, d := range drivers {
		if d.Revision != "" {
			p.Algorithm += "+" + d.Revision
		}
	}
	if len(q.MemberSHA256) > 0 {
		p.Algorithm += "+member-sha256/1"
	}
	if q.VerifyCapture {
		p.Algorithm += c.CaptureVersion
	}
	if len(q.MatchSHA256) > 0 {
		p.Algorithm += "+sha256-selection/1"
	}
	if q.ListOnly {
		p.Algorithm += "+listing/1"
	}
	if q.SaveIndex || q.FromIndex != "" {
		if len(filesystems) == 0 {
			p.Algorithm += "+carveindex/1"
		} else if len(drivers) > 0 {
			p.Algorithm += c.MixedIndexVersion
		} else {
			p.Algorithm += "+fileindex/1"
		}
	}
	if q.TrackBatches {
		p.Algorithm += c.BatchIndexVersion
	}
	if q.RefreshIndex != "" {
		p.Algorithm += c.RefreshVersion
		if q.ScanWithHash {
			p.Algorithm += c.StreamRefreshVersion
		}
	}
	if p.IndexedSelection() {
		p.Algorithm += c.IndexedSelectionVersion
	} else if q.Selecting() {
		p.Algorithm += "+selection/1"
	}
	if q.NoDedup {
		p.Algorithm += "+keep-leaves/1"
	}
	if len(q.Methods) != 0 {
		p.Algorithm += "+methods/1"
		if q.ReplayAt != "" {
			p.Algorithm += c.ReplayPointVersion
		}
		if q.ScanAllocated {
			p.Algorithm += "+allocated-leaves/1"
		}
	}
	if q.InodeInspection() {
		p.Algorithm += "+inode-inspection/1"
		if q.InodeMap {
			p.Algorithm += "+inode-map/1"
		}
		if q.InodeDetails {
			p.Algorithm += "+inode-details/1"
		}
	}
	if q.InspectDirectories {
		p.Algorithm += "+directory/2"
		if q.IncludeLiveDirectories {
			p.Algorithm += "+directory-parents/1"
		}
		if len(q.Methods) > 0 {
			p.Algorithm += "+directory-slots/1"
		}
		if q.DirectoryHistory {
			p.Algorithm += "+directory-history/6"
			if q.DirectoryFileHistory {
				p.Algorithm += "+directory-files/1"
			}
		}
	}
	if q.InspectAllocation.Valid() {
		p.Algorithm += "+allocation/1"
		if q.AllocationBins > 0 {
			p.Algorithm += "+allocation-bins/1"
		}
		if q.AllocationHistory {
			p.Algorithm += "+allocation-history/1"
			if q.PriorFile != nil {
				p.Algorithm += "+prior-file/1"
			}
		}
	}
	if q.InspectLVM {
		p.Algorithm += "+" + lvm2.InspectVersion
		if q.LVMHistory {
			p.Algorithm += "+history/1"
		}
	}
	if q.InspectMD {
		p.Algorithm += "+md-inspect/2"
	}
	if q.MemberPartitions {
		p.Algorithm += "+member-partitions/1"
	}
	if q.LayoutOnly || q.Partition > 0 || q.MemberPartitions {
		p.Algorithm += "+partitions/1"
	}
	if len(drivers) > 0 && len(filesystems) > 0 {
		p.Algorithm += "+correlate/1"
	}
	if q.FreeCarvesOnly {
		p.Algorithm += "+free-carves/1"
		if q.ScanConfirmedFree {
			p.Algorithm += c.FreeScanVersion
			if len(q.Methods) == 0 {
				p.Algorithm += c.MappedScanVersion
			}
		}
	}
	if q.OuterOnly {
		p.Algorithm += "+outer-only/1"
	}
	p.View = c.ViewDescriptor{ID: "raw-0", Version: "raw/1", Kind: "file", Read: q.Read}
	origins := p.Origins
	if q.Device {
		origins = []c.Origin{p.Origin}
		p.View.Kind = "block"
	}
	p.Placement, err = source.BlockPlacement(origins, q.Work, q.Output)
	if err != nil {
		return c.PlanSpec{}, err
	}
	if p.Placement != "" {
		if q.RefreshIndex != "" {
			return p, fmt.Errorf("%w: refresh currently requires file-backed inputs", c.ErrGrant)
		}
		p.Algorithm += "+linux-block/1"
	}
	if root != nil {
		p.Algorithm += "+" + graph.Version
		hasUBI := false
		hasMD, hasLVM, hasImage, hasNAND := false, false, false, false
		for _, layer := range q.Storage.Views {
			hasMD = hasMD || layer.Kind == "md"
			hasLVM = hasLVM || layer.Kind == "lvm2"
			hasImage = hasImage || layer.Kind == "qcow2"
			hasNAND = hasNAND || layer.Kind == "nand"
			hasUBI = hasUBI || layer.Kind == "ubi"
		}
		if hasUBI {
			p.Algorithm += "+" + ubi.Algorithm
		}
		if hasNAND {
			p.Algorithm += "+" + flash.Algorithm
		}
		if hasImage {
			p.Algorithm += "+" + qcow2.Algorithm
		}
		if hasMD {
			if q.InspectMD {
				return c.PlanSpec{}, c.ErrGrant
			}
			p.Algorithm += "+" + md.Algorithm
			for _, layer := range q.Storage.Views {
				if layer.MD != nil && layer.MD.InputsSHA256 != "" {
					p.Algorithm += "+md-inputs/1"
					break
				}
			}
		}
		if hasLVM {
			if q.InspectLVM {
				return c.PlanSpec{}, c.ErrGrant
			}
			p.Algorithm += "+" + lvm2.Algorithm
			for _, layer := range q.Storage.Views {
				if layer.LVM != nil && layer.LVM.MappingDigest != "" {
					p.Algorithm += "+lvm-mapping/1"
					break
				}
			}
			for _, layer := range q.Storage.Views {
				if layer.LVM != nil && layer.LVM.InventoryDigest != "" {
					p.Algorithm += "+lvm-inventory/1"
					break
				}
			}
		}
		p.View = graph.Grant(root, q.Read, q.Gaps)
		if len(q.Storage.Attachments) > 0 {
			p.Algorithm += "+members/1"
			if graph.SharedLVM(root) {
				p.Algorithm += "+lvm-siblings/1"
				if hasMD {
					p.Algorithm += "+lvm-md-rows/1+lvm-md-stripes/1"
				}
			}
		}
	}
	if q.CarveFilter != nil {
		p.Algorithm += "+carve-filter/1"
	}
	if f := q.CarveFilter; f != nil && f.MaxFileBlocks > 0 {
		p.Algorithm += "+prefix-limit/1"
	}
	if f := q.CarveFilter; f != nil && (f.MaxStreamBlocks > 0 || f.MaxFooterSearchBlocks > 0) {
		if _, e := driver.Windows(drivers, q); e != nil {
			return p, fmt.Errorf("%w: missing driver for requested validation window", e)
		}
		p.Algorithm += "+validation-window/1"
	}
	if f := q.CarveFilter; f != nil && (f.MinConfidence != nil || f.MinGrade != "") {
		p.Algorithm += "+reference-score/1"
	}
	if q.Budget.ScanSeconds > 0 {
		p.Algorithm += "+scan-time/1"
	}
	if q.ScanWorkers > 0 {
		p.Algorithm += "+parallel-search/1"
	}
	if q.ScanShards > 0 {
		p.Algorithm += "+scan-shards/1"
	}
	if q.ScanWithHash {
		p.Algorithm += "+scan-with-hash/1"
	}
	if q.CopyToLimit {
		if len(drivers)+len(filesystems) == 0 {
			return p, c.ErrGrant
		}
		p.Algorithm += c.CopyLimitVersion
		if q.Budget.PayloadBytes > 0 {
			p.Algorithm += c.PayloadVersion
		}
	}
	if q.PortableNames {
		if !q.ValidNameScope() || len(filesystems) == 0 {
			return p, fmt.Errorf("%w: portable names require file system recovery", c.ErrGrant)
		}
		p.Algorithm += c.PortableNamesVersion
	}
	if q.JoinFragments {
		if len(drivers)+len(filesystems) == 0 {
			return p, c.ErrGrant
		}
		p.Algorithm += c.JoinVersion
	}
	if q.Jobs > 0 {
		if len(drivers)+len(filesystems) == 0 {
			return p, c.ErrGrant
		}
		p.Algorithm += c.ExportVersion
	}
	if q.PreviewBudget > 0 {
		if len(drivers)+len(filesystems) == 0 {
			return p, c.ErrGrant
		}
		p.Algorithm += c.SampleVersion
	}
	if q.Budget.CheckpointBytes != 0 {
		p.Algorithm += c.CheckpointVersion
	}
	if q.Paced() {
		p.Algorithm += c.ReadRateVersion
	}
	if q.ReportOnly {
		p.Algorithm += ReportVersion
	}
	b, err := json.Marshal(p)
	if err != nil {
		return c.PlanSpec{}, err
	}
	if len(b) > 1<<20 {
		return c.PlanSpec{}, c.ErrBudget
	}
	h := sha256.Sum256(b)
	p.ID = hex.EncodeToString(h[:])
	return p, nil
}

// BoundPlan checks only the approved plan's serialized identity. It
// may be used for offline receipt verification, never to authorize source
// access. ValidateWith must still rebuild before opening image content.
func BoundPlan(p c.PlanSpec, g c.Grant) bool {
	if p.Schema != c.Schema || p.ID == "" || p.ID != g.PlanID {
		return false
	}
	p.ID = ""
	b, e := json.Marshal(p)
	if e != nil || len(b) > 1<<20 {
		return false
	}
	h := sha256.Sum256(b)
	return g.PlanID == hex.EncodeToString(h[:])
}

func Validate(p c.PlanSpec, g c.Grant) error { return ValidateWith(driver.Registry{}, p, g) }
func ValidateWith(reg driver.Registry, p c.PlanSpec, g c.Grant) error {
	if g.PlanID == "" || g.PlanID != p.ID {
		return c.ErrGrant
	}
	latest, err := PlanWith(reg, p.Request)
	if err != nil {
		return err
	}
	if latest.ID != g.PlanID {
		return c.ErrIdentity
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	expected, _ := json.Marshal(latest)
	if string(b) != string(expected) {
		return c.ErrGrant
	}
	return nil
}

func validateMembers(filesystems []driver.Filesystem, slots []f.Slot) error {
	for _, fs := range filesystems {
		layout, ok := fs.Driver.(f.MultiDevice)
		if !ok && len(slots) == 1 {
			continue
		}
		if !ok {
			return fmt.Errorf("%w: %s requires one volume", c.ErrGrant, fs.Spec.Name)
		}
		if err := layout.ValidateMembers(append([]f.Slot(nil), slots...)); err != nil {
			return fmt.Errorf("%w: %s member layout: %w", c.ErrGrant, fs.Spec.Name, err)
		}
	}
	return nil
}
