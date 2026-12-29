package engine

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
)

// Build the same metadata set irrespective of the selector. In particular,
// omitting a named file cannot bring its suppressed block tails back to life.
// Enumeration is atomic. A resumed preview starts again and must agree with
// the last complete listing before replacing it.
func (x *run) discover(selected []driver.Filesystem) (c.Report, error) {
	if x.state.Plan.Request.FromIndex != "" {
		return x.fromIndex()
	}
	tmp := *x
	stage := &job.State{Plan: x.state.Plan}
	stage.Plan.Request.ListOnly = true
	tmp.state = stage
	if e := tmp.filesystems(selected); e != nil {
		return c.Report{}, e
	}
	return stage.Report, nil
}

func inDirectory(dir string, o *c.Object) bool {
	if dir == "" {
		return true
	}
	for _, link := range o.Links {
		if catalog.Confirmed(link) && strings.HasPrefix(link.Path, dir+"/") {
			return true
		}
	}
	return false
}

// An inode number is local to one volume, tree and incarnation. Separate
// streams of that incarnation are one object. A candidate ID selects one
// specific stream. A narrowed directory still needs its own proven links.
func ambiguousObjects(q c.Request, all []c.Candidate) []string {
	if len(q.ObjectIDs) == 0 {
		return nil
	}
	type version struct {
		key    c.FileKey
		status string
	}
	seen := map[string]version{}
	conflicts := map[string]bool{}
	for _, a := range all {
		if a.File == nil || !q.Selects(a) || !inDirectory(q.Directory, a.File) {
			continue
		}
		key := a.File.Key
		key.Stream = ""
		v := version{key, a.File.Status}
		if old, ok := seen[key.Object]; ok && old != v {
			conflicts[key.Object] = true
		}
		seen[key.Object] = v
	}
	var ids []string
	for _, id := range q.ObjectIDs {
		if conflicts[id] {
			ids = append(ids, id)
		}
	}
	return ids
}

func verifySelection(p c.PlanSpec, r *c.Report) error {
	if p.IndexedSelection() {
		return catalog.IndexedDelivery(p, r, true)
	}
	q := p.Request
	if r.HasExclusions() {
		return c.ErrCorrupt
	}
	if r.Summary.ReusedIndex != q.FromIndex {
		return c.ErrIdentity
	}
	if !q.Selecting() {
		return nil
	}
	expected := ambiguousObjects(q, r.Candidates)
	if !slices.Equal(expected, r.Summary.AmbiguousObjects) {
		return c.ErrCorrupt
	}
	for _, a := range r.Candidates {
		if !q.Selects(a) {
			return c.ErrGrant
		}
		if _, ok := slices.BinarySearch(expected, a.File.Key.Object); ok && a.Disposition != "withheld" {
			return c.ErrGrant
		}
	}
	return nil
}

func (x *run) selectObjects(selected []driver.Filesystem) error {
	st := x.state
	q := st.Plan.Request
	r := &st.Report
	if !q.ListOnly && (!q.Selecting() && q.FromIndex == "" || st.Phase != "filesystem") {
		return c.ErrCorrupt
	}
	if len(st.Report.Receipts) > 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Checked != 0 || len(st.Markers.Groups) != 0 {
		return c.ErrCorrupt
	}
	if q.ListOnly && st.Phase != "scan" && st.Phase != "done" {
		return c.ErrCorrupt
	}
	raw, e := x.discover(selected)
	if e != nil {
		return e
	}
	vol, e := catalog.Volume(x.view)
	if e != nil {
		return e
	}
	byDriver := make(map[string]*c.Progress)
	for i := range raw.Filesystems {
		p := &raw.Filesystems[i]
		byDriver[p.Driver.Name] = p
	}
	ambiguous := ambiguousObjects(q, raw.Candidates)
	// Discovery has already enumerated the authorized metadata set. Compare
	// it here, before discarding unselected records; never reopen another
	// file or copy its identifiers, paths or mappings into the output.
	var deleted catalog.DeletedReview
	if q.Selecting() || q.Directory != "" {
		if _, ok := byDriver["ntfs"]; ok {
			deleted, e = catalog.ReviewDeleted(x.ctx, raw.Candidates, catalog.MaxDeletedRanges)
			if e != nil {
				return e
			}
		}
	}
	matched := make(map[string]bool)
	var output []c.Candidate
	var unmatched []string
	var withheld int
	for at, a := range raw.Candidates {
		if e = x.ctx.Err(); e != nil {
			return e
		}
		p := byDriver[a.Driver]
		if p == nil || a.File == nil || a.Grade != "listed" || a.Disposition != "listed" || a.ViewID != vol.ID() || a.ID != catalog.FileID(a.Driver, a.File.Key) {
			return c.ErrCorrupt
		}
		if !q.Selects(a) || q.ListOnly && !inDirectory(q.Directory, a.File) {
			p.Filtered++
			continue
		}
		if len(q.CandidateIDs) != 0 {
			matched[a.ID] = true
		} else if len(q.ObjectIDs) != 0 {
			matched[a.File.Key.Object] = true
		}
		if _, conflict := slices.BinarySearch(ambiguous, a.File.Key.Object); conflict {
			a.Evidence = append(a.Evidence, c.Finding{Check: "selection", Result: "ambiguous", Reason: "object number occurs in multiple versions or trees; select candidate IDs"})
			if !q.ListOnly {
				a.Disposition = "withheld"
				withheld++
			}
		} else if !q.ListOnly {
			a, e = catalog.File(x.ctx, vol, q, a.Driver, p.Probe, *a.File)
			if e != nil {
				return e
			}
			if a.Disposition == "withheld" {
				withheld++
			}
		}
		a.NTFSMappingBeforeSelection = deleted.BeforeSelection(at, a)
		output = append(output, a)
	}
	for _, set := range [][]string{q.CandidateIDs, q.ObjectIDs} {
		for _, id := range set {
			if !matched[id] {
				unmatched = append(unmatched, id)
			}
		}
	}
	if e = x.file.Check(); e != nil {
		return e
	}
	if st.Phase == "done" {
		if !sameListing(r.Filesystems, raw.Filesystems) || !sameListing(r.Candidates, output) || !sameListing(r.Summary.Unmatched, unmatched) || !slices.Equal(r.Summary.AmbiguousObjects, ambiguous) {
			return c.ErrIdentity
		}
	}
	r.Filesystems = raw.Filesystems
	r.Candidates = output
	r.Summary.Withheld = withheld
	r.Summary.Unmatched = unmatched
	r.Summary.AmbiguousObjects = ambiguous
	if q.FromIndex != "" {
		if e = x.event("index-loaded"); e != nil {
			return e
		}
	}
	r.Summary.ReusedIndex = q.FromIndex
	if !q.ListOnly {
		return nil
	}
	if e = x.ctx.Err(); e != nil {
		return e
	}
	st.Phase = "done"
	r.Summary.Status = "completed"
	if len(x.losses) > 0 || len(ambiguous) > 0 || len(unmatched) != 0 || r.Layout != nil && r.Layout.Status != "consistent" {
		r.Summary.Status = "partial"
	}
	for _, p := range r.Filesystems {
		if p.Status == "unsupported" || p.Status == "partial" || len(p.Issues) > 0 {
			r.Summary.Status = "partial"
		}
	}
	for _, m := range r.Attachments {
		if m.Missing || len(m.Gaps) > 0 {
			r.Summary.Status = "partial"
		}
	}
	if q.SaveIndex {
		if e = x.finishIndex(); e != nil {
			return e
		}
	}
	return x.save("done")
}

func sameListing(a, b any) bool {
	left, e := json.Marshal(a)
	if e != nil {
		return false
	}
	right, e := json.Marshal(b)
	return e == nil && bytes.Equal(left, right)
}
