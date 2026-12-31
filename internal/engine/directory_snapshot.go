package engine

import (
	"context"
	"reflect"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// CheckDirectorySnapshot replays the saved plan, metadata scope and
// directory digest checks only. No source is opened. The saved driver
// version must agree with the plan. Recognition of a method by the
// current registry is not proof that its old implementation was correct.
func CheckDirectorySnapshot(ctx context.Context, reg driver.Registry, st *job.State, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if st == nil || !policy.BoundPlan(st.Plan, c.Grant{PlanID: id}) {
		return c.ErrIdentity
	}
	p, r := st.Plan, &st.Report
	q, s, a := p.Request, r.Summary, r.Directories
	if st.Phase != "done" || a == nil || !q.InspectDirectories {
		return c.ErrRange
	}
	if st.Checked != 0 || len(st.Markers.Groups) != 0 || len(st.Markers.Gaps) != 0 || st.TrimSeal != "" || st.TrimCount != 0 || st.StreamCursor != 0 ||
		st.ReusedMarkerDigest != "" || st.DiscoveryScope != "" || len(st.RegionHashes) != 0 || len(st.RefreshMask) != 0 ||
		len(r.BlockSizes) != 0 || len(r.BackupLayouts) != 0 || len(r.CaptureMatches) != 0 ||
		st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Batch != nil || len(r.Candidates) != 0 || len(r.Receipts) != 0 || len(r.Trimmed) != 0 || r.RawFragments != nil ||
		r.MD != nil || r.LVM != nil || r.Allocation != nil || r.Inodes != nil || len(r.Filesystems) != 0 || len(r.Volumes) != 0 ||
		s.ReadBytes < 0 || q.Budget.ReadBytes < 0 || q.Budget.ReadBytes != 0 && s.ReadBytes > q.Budget.ReadBytes {
		return c.ErrCorrupt
	}
	tokens := strings.Split(p.Algorithm, "+")
	selected := len(q.Methods) != 0
	if !slices.Contains(tokens, "directory/2") || slices.Contains(tokens, "directory-slots/1") != selected ||
		slices.Contains(tokens, "directory-parents/1") != q.IncludeLiveDirectories ||
		slices.Contains(tokens, "directory-files/1") != q.DirectoryFileHistory || q.DirectoryFileHistory && !q.DirectoryHistory ||
		slices.Contains(tokens, "directory-history/6") != q.DirectoryHistory || q.DirectoryHistory && selected ||
		len(p.Filesystems) != 1 || p.Filesystems[0] != a.Driver || len(q.Drivers) != 1 || q.Drivers[0] != a.Driver.Name ||
		len(q.Methods) > 1 || q.InodeInspection() || q.ListOnly || q.SaveIndex || q.FromIndex != "" || q.InspectAllocation.Valid() || q.Selecting() ||
		len(r.Attachments) != 0 || q.Storage != nil && len(q.Storage.Attachments) != 0 {
		return c.ErrCorrupt
	}
	want := "completed"
	if a.Status != "completed" || r.Layout != nil && r.Layout.Status != "consistent" {
		want = "partial"
	}
	// Directory diagnostics do not scan for headers or deliver files.
	// Explicitly verified data members must have been free of gaps.
	expected := c.Summary{JobID: id, Status: want, ReadBytes: s.ReadBytes, ScanProgress: st.ScanCheckpoint(false)}
	if !reflect.DeepEqual(s, expected) {
		return c.ErrCorrupt
	}
	base, e := savedInspectionBase(p, r, nil)
	if e != nil {
		return e
	}
	actual, e := directoryDigest(base, *a)
	if e != nil || actual != st.Digest {
		return c.ErrCorrupt
	}
	w := p.View.Read
	if r.Layout != nil {
		w = *r.Layout.Selected.Available
	}
	if st.Cursor != w.Offset {
		return c.ErrCorrupt
	}
	w.Offset = 0
	_, systems, e := reg.Resolve(q.Drivers)
	if e != nil || len(systems) != 1 {
		return c.ErrIdentity
	}
	if selected {
		methods, err := driver.SelectMethods(systems, q.Methods)
		if err != nil || !slices.Equal(methods, q.Methods) {
			return c.ErrIdentity
		}
	}
	inspector, ok := f.ForDirectoryInspection(systems[0].Driver, selected)
	if !ok {
		return c.ErrIdentity
	}
	if _, ok := inspector.(f.DirectoryParentInspector); q.IncludeLiveDirectories && !ok {
		return c.ErrIdentity
	}
	opts := f.DirectoryOptions{IncludeLive: q.IncludeLive, Limit: min(q.Budget.Candidates, 32768)}
	if !directoryScope(q, a, &opts) {
		return c.ErrCorrupt
	}
	if selected {
		ext, ok := systems[0].Driver.(f.UntrackedDirectoryMethod)
		if !validSlottedEvidence(a, w, opts, ok && ext.UntrackedDirectoryNames()) {
			return c.ErrCorrupt
		}
	} else {
		if _, ok := inspector.(f.DirectoryHistorian); q.DirectoryHistory && !ok {
			return c.ErrIdentity
		}
		if _, ok := inspector.(f.DirectoryFileHistorian); q.DirectoryFileHistory && !ok {
			return c.ErrIdentity
		}
		if !validDirectoryReportScope(a, w, opts, q.DirectoryHistory, q.DirectoryFileHistory) {
			return c.ErrCorrupt
		}
	}
	// The offline tree exposes exactly the evidence kinds understood by
	// its filter. Never attach a meaning to an unknown driver label.
	for i := range a.Entries {
		switch a.Entries[i].Evidence {
		case "row", "slack", "journal":
		default:
			return c.ErrCorrupt
		}
	}
	return ctx.Err()
}
