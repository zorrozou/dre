package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// Each logical leaf belongs to one complete, bounded directory view.
// All its published witnesses must agree on root, generation and epoch.
// Source copies must be disjoint from inventory and journal endpoints.
func validDirectoryIndexes(r *c.DirectoryReport, w c.Span, seen map[int64]bool) bool {
	type snapshot struct {
		root        c.DirectoryIndexProof
		at, release uint32
	}
	type counts struct{ roots, leaves int }
	inv := make(map[string]counts)
	logs := make(map[uint32]bool)
	for _, p := range r.Pages {
		if j := p.Journal; j != nil && j.LogBlock != 0 {
			if logs[j.LogBlock] {
				return false
			}
			logs[j.LogBlock] = true
		}
		if p.State != "active" || p.InodeRecord != nil || p.Journal != nil || p.Checksum != "passed" {
			continue
		}
		count := inv[p.Owner]
		switch p.Kind {
		case "index-root", "root":
			count.roots++
		case "leaf":
			count.leaves++
		default:
			continue
		}
		inv[p.Owner] = count
	}
	roots := make(map[string]snapshot)
	leafs := make(map[int]bool)
	logical := make(map[[2]int]bool)
	for i, p := range r.Pages {
		j := p.Journal
		if j == nil {
			continue
		}
		home := r.Pages[j.HomePage]
		x := j.Index
		if x == nil {
			if home.Kind != "root" || home.Parent == "" {
				return false
			}
			continue
		}
		// The layout, old names and removals share one bounded window.
		// Sequence subtraction is modular. Sum in uint64 to reject overflow.
		empty := uint64(j.VerifiedBetween) + uint64(x.EmptyBefore) + uint64(x.EmptyTail)
		if empty > 16 || j.Sequence != x.RootSequence && j.Sequence-x.RootSequence != 1+x.EmptyBefore {
			return false
		}
		if home.Kind != "leaf" || home.Parent != "" || x.RootPage < 0 || x.RootPage >= i || x.RootLogBlock == 0 ||
			j.LogBlock == 0 || j.LogBlock == x.RootLogBlock ||
			x.RootOffset%r.BlockSize != 0 || !w.Contains(c.Span{Offset: x.RootOffset, Length: r.BlockSize}) {
			return false
		}
		if checked := inv[p.Owner]; checked.roots != 1 || checked.leaves != int(x.LeafCount) {
			return false
		}
		root := r.Pages[x.RootPage]
		if root.Kind != "index-root" || root.Parent == "" || root.Owner != p.Owner || root.Generation != p.Generation || root.State != "active" || root.Checksum != "passed" || root.InodeRecord != nil || root.Journal != nil {
			return false
		}
		k := [2]int{x.RootPage, int(x.LogicalLeaf)}
		if logical[k] || leafs[j.HomePage] {
			return false
		}
		logical[k], leafs[j.HomePage] = true, true
		s := snapshot{*x, j.Sequence, j.ReleaseSequence}
		s.root.LogicalLeaf = 0
		s.root.LogicalNode = 0
		prev, ok := roots[p.Owner]
		if !validIndexRoutes(x, j, r.BlockSize, w, seen, logs, !ok) {
			return false
		}
		if ok {
			if !reflect.DeepEqual(prev, s) {
				return false
			}
		} else {
			if seen[x.RootOffset] {
				return false
			}
			roots[p.Owner] = s
			seen[x.RootOffset] = true
		}
	}
	return true
}

func validDirectoryReport(r *c.DirectoryReport, w c.Span, options f.DirectoryOptions, history bool) bool {
	return validDirectoryReportScope(r, w, options, history, false)
}

func validDirectoryReportScope(r *c.DirectoryReport, w c.Span, options f.DirectoryOptions, history, files bool) bool {
	if files && !history {
		return false
	}
	if r.Status != "completed" && r.Status != "partial" || r.Uninitialized < 0 || r.Scanned < 0 || r.Unreadable < 0 || r.Suppressed < 0 || r.Unmatched < 0 || len(r.Issues) > 96 || len(r.Pages)+len(r.Entries) > options.Limit {
		return false
	}
	if !r.Probe.Matched || r.Probe.Unsupported != "" {
		return r.Status == "partial" && len(r.Pages) == 0 && len(r.Entries) == 0
	}
	if r.Volume != r.Probe.VolumeID || r.BlockSize < 1 || r.BlockSize != r.Probe.BlockSize || r.Scanned > w.Length/r.BlockSize || r.Uninitialized > w.Length/r.BlockSize-r.Scanned || r.Unreadable > w.Length/r.BlockSize-r.Scanned-r.Uninitialized {
		return false
	}
	seen := make(map[int64]bool)
	// A sequence number denotes just one version of a given parent.
	// A page between two consecutive removals plays both roles.
	type version struct {
		home     int
		sequence uint32
	}
	sources := map[int64]version{}
	positions := map[version]int64{}
	after := map[int64]bool{}
	if !validInlineDirectoryPages(r, w, seen) {
		return false
	}
	for i, p := range r.Pages {
		if p.Node != nil || p.Mapping != nil || p.Leaf != nil || !w.Contains(p.Span) || p.InodeRecord == nil && (p.Length != r.BlockSize || p.Offset%r.BlockSize != 0) || p.Owner == "" || p.Generation == "" || p.Kind == "" || seen[p.Offset] {
			return false
		}
		if p.State != "active" && p.State != "released" || p.Checksum != "passed" && p.Checksum != "unavailable" {
			return false
		}
		if j := p.Journal; j != nil {
			if !history || j.HomePage < 0 || j.HomePage >= i || p.Kind != "journal" || p.State != "active" || p.Checksum != "passed" || p.Parent != "" || j.AfterOffset%r.BlockSize != 0 || j.AfterOffset == p.Offset || !w.Contains(c.Span{Offset: j.AfterOffset, Length: r.BlockSize}) || !j.ValidInterval() {
				return false
			}
			home := r.Pages[j.HomePage]
			if home.InodeRecord != nil || home.Journal != nil || home.Owner != p.Owner || home.Generation != p.Generation || home.State != "active" || home.Checksum != "passed" || home.Offset == j.AfterOffset {
				return false
			}
			key := version{j.HomePage, j.Sequence}
			if _, ok := positions[key]; ok {
				return false
			}
			positions[key] = p.Offset
			sources[p.Offset] = key
		} else if p.Kind == "journal" {
			return false
		}
		seen[p.Offset] = true
	}
	pending := map[int]bool{}
	for i, p := range r.Pages {
		if j := p.Journal; j != nil {
			key := version{j.HomePage, j.ReleaseSequence}
			if off, ok := positions[key]; ok && off != j.AfterOffset {
				return false
			}
			source, shared := sources[j.AfterOffset]
			if after[j.AfterOffset] || seen[j.AfterOffset] && (!shared || source != key) {
				return false
			}
			positions[key] = j.AfterOffset
			after[j.AfterOffset] = true
			seen[j.AfterOffset] = true
			pending[i] = true
		}
	}
	if history && !validDirectoryIndexes(r, w, seen) {
		return false
	}
	filesSeen := fileHistoryChecks{}
	rows := make(map[int64]bool)
	for _, entry := range r.Entries {
		if entry.Slot != nil || entry.Kind != "file" && entry.Kind != "directory" || entry.Page < 0 || entry.Page >= len(r.Pages) || entry.Object == "" || entry.Evidence == "" || rows[entry.Offset] {
			return false
		}
		if entry.Target != "deleted" && !(options.IncludeLive && entry.Target == "allocated") {
			return false
		}
		if !r.Pages[entry.Page].Contains(c.Span{Offset: entry.Offset, Length: 1}) || len(entry.NameHex) > 510 || !utf8.ValidString(entry.Display) {
			return false
		}
		b, e := hex.DecodeString(entry.NameHex)
		if e != nil || strings.ToLower(entry.NameHex) != entry.NameHex {
			return false
		}
		path, ok := (names.Path{}).Child(string(b))
		if !ok || path.String() != entry.Display {
			return false
		}
		page := r.Pages[entry.Page]
		if page.InodeRecord != nil && (entry.Offset%4 != 0 || entry.Evidence != "row" && entry.Evidence != "slack" || !page.Contains(c.Span{Offset: entry.Offset, Length: int64(8 + len(b))})) {
			return false
		}
		if entry.FileRelease != nil {
			if !files || !filesSeen.valid(r, w, entry, seen, len(b)) {
				return false
			}
			delete(pending, entry.Page)
		} else if x := entry.Release; x != nil {
			if page.Journal == nil || entry.Kind != "directory" || entry.Evidence != "journal" || entry.Target != "deleted" || x.RootPage < 0 || x.RootPage >= entry.Page || x.BeforeRecord == x.AfterRecord || !w.Contains(c.Span{Offset: x.BeforeRecord, Length: 1}) || !w.Contains(c.Span{Offset: x.AfterRecord, Length: 1}) {
				return false
			}
			before := x.BeforeRecord - x.BeforeRecord%r.BlockSize
			after := x.AfterRecord - x.AfterRecord%r.BlockSize
			if before == after || seen[before] || seen[after] || !w.Contains(c.Span{Offset: before, Length: r.BlockSize}) || !w.Contains(c.Span{Offset: after, Length: r.BlockSize}) {
				return false
			}
			child := r.Pages[x.RootPage]
			if child.Journal != nil || child.Owner != entry.Object || child.Parent != page.Owner || child.State != "released" || child.Checksum != "passed" {
				return false
			}
			delete(pending, entry.Page)
		} else if page.Journal != nil || entry.Evidence == "journal" {
			return false
		}
		rows[entry.Offset] = true
	}
	return len(pending) == 0
}

// Validate the narrow grant separately before admitting allocated
// directories to either the ordinary or the slotted report validator.
func directoryScope(q c.Request, a *c.DirectoryReport, opt *f.DirectoryOptions) bool {
	if q.DirectoryFileHistory && (!q.DirectoryHistory || !q.InspectDirectories || len(q.Methods) != 0) {
		return false
	}
	if !q.IncludeLiveDirectories {
		return true
	}
	if q.IncludeLive || !q.InspectDirectories {
		return false
	}
	for i := range a.Entries {
		x := &a.Entries[i]
		if x.Target != "allocated" {
			continue
		}
		if x.Kind != "directory" || x.Evidence != "row" || x.Page < 0 || x.Page >= len(a.Pages) || a.Pages[x.Page].State != "active" || a.Pages[x.Page].Journal != nil {
			return false
		}
	}
	opt.IncludeLive = true
	return true
}

func inspectDirectories(ctx context.Context, reg driver.Registry, st *job.State, v content.View, resume bool, layoutID string) (string, error) {
	q := st.Plan.Request
	_, fs, e := reg.Resolve(q.Drivers)
	if e != nil {
		return "", e
	}
	if len(fs) != 1 || len(st.Plan.Filesystems) != 1 || fs[0].Spec != st.Plan.Filesystems[0] {
		return "", c.ErrIdentity
	}
	selected := len(q.Methods) > 0
	if selected {
		methods, err := driver.SelectMethods(fs, q.Methods)
		if err != nil || len(methods) != 1 || !reflect.DeepEqual(methods, q.Methods) || q.DirectoryHistory {
			return "", c.ErrIdentity
		}
	}
	provider, ok := f.ForDirectoryInspection(fs[0].Driver, selected)
	if !ok {
		return "", c.ErrIdentity
	}
	vol, e := catalog.Volume(v)
	if e != nil {
		return "", e
	}
	probe, e := fs[0].Driver.Probe(ctx, vol)
	if e != nil {
		return "", e
	}
	options := f.DirectoryOptions{IncludeLive: q.IncludeLive, Limit: min(q.Budget.Candidates, 32768)}
	report := c.DirectoryReport{Driver: fs[0].Spec, Probe: probe, Status: "partial"}
	if probe.Matched && probe.Unsupported == "" {
		if q.DirectoryFileHistory {
			history, ok := provider.(f.DirectoryFileHistorian)
			_, parents := provider.(f.DirectoryParentInspector)
			if !ok || !q.DirectoryHistory || selected || q.IncludeLiveDirectories && (!parents || q.IncludeLive) {
				return "", c.ErrIdentity
			}
			report, e = history.InspectDirectoryFileHistory(ctx, vol, probe, options, q.IncludeLiveDirectories)
		} else if q.IncludeLiveDirectories {
			parents, ok := provider.(f.DirectoryParentInspector)
			if !ok || q.IncludeLive {
				return "", c.ErrIdentity
			}
			report, e = parents.InspectDirectoryParents(ctx, vol, probe, options, q.DirectoryHistory)
		} else if q.DirectoryHistory {
			historian, ok := provider.(f.DirectoryHistorian)
			if !ok {
				return "", c.ErrIdentity
			}
			report, e = historian.InspectDirectoryHistory(ctx, vol, probe, options)
		} else {
			report, e = provider.InspectDirectories(ctx, vol, probe, options)
		}
		if e != nil {
			return "", e
		}
	}
	member, ok := vol.Member("data")
	if !ok || report.Driver != fs[0].Spec || report.Probe != probe {
		return "", c.ErrCorrupt
	}
	if !directoryScope(q, &report, &options) {
		return "", c.ErrCorrupt
	}
	read := member.View.Descriptor().Read
	if selected {
		ext, ok := fs[0].Driver.(f.UntrackedDirectoryMethod)
		if !validSlottedEvidence(&report, read, options, ok && ext.UntrackedDirectoryNames()) {
			return "", c.ErrCorrupt
		}
	} else if !validDirectoryReportScope(&report, read, options, q.DirectoryHistory, q.DirectoryFileHistory) {
		return "", c.ErrCorrupt
	}
	if resume && !reflect.DeepEqual(st.Report.Directories, &report) {
		return "", c.ErrIdentity
	}
	digest, err := directoryDigest(layoutID, report)
	if err == nil {
		st.Report.Directories = &report
	}
	return digest, err
}

func directoryDigest(layoutID string, report c.DirectoryReport) (string, error) {
	b, e := json.Marshal(report)
	if e != nil {
		return "", e
	}
	if len(b) > 10<<20 {
		return "", c.ErrBudget
	}
	h := sha256.New()
	h.Write([]byte(layoutID))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (x *run) finishMetadataInspection() error {
	st := x.state
	r := &st.Report
	selected := st.Plan.Request.InodeInspection()
	missing, complete := r.Directories == nil, r.Directories != nil && r.Directories.Status == "completed"
	if selected {
		missing, complete = r.Inodes == nil, r.Inodes != nil && r.Inodes.Status == "completed"
	}
	if selected && r.Directories != nil || !selected && r.Inodes != nil || missing != layoutReportOnly(st) || len(r.Trimmed) != 0 || r.Summary.Delivered != 0 || r.Summary.Written != 0 || r.Summary.Candidates != 0 || st.Batch != nil || r.MD != nil || r.LVM != nil || r.Allocation != nil || r.RawFragments != nil || len(r.Filesystems) > 0 || len(r.Volumes) > 0 || len(r.Candidates) > 0 || len(r.Receipts) > 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Phase != "scan" && st.Phase != "done" {
		return c.ErrCorrupt
	}
	if e := x.ctx.Err(); e != nil {
		return e
	}
	if e := x.file.Check(); e != nil {
		return e
	}
	st.Phase = "done"
	r.Summary.Status = "completed"
	if !complete || r.Layout != nil && r.Layout.Status != "consistent" {
		r.Summary.Status = "partial"
	}
	return x.save("done")
}
