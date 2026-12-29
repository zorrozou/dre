package dre

import (
	"cmp"
	"context"
	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/safefs"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"math"
	"slices"
	"strings"
)

// TreeQuery reads an immediate directory or an independent list of hints.
// Filters limit the result, never grant access or change the job.
type TreeQuery struct {
	Directory string `json:"directory,omitempty"`
	Unplaced  bool   `json:"unplaced,omitempty"`
	Driver    string `json:"driver,omitempty"`
	Object    string `json:"object,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// TreeCounts cover the whole filtered selection, before pagination. One
// candidate can have many names and many receipts. An alias is not a copy.
type TreeCounts struct {
	Candidates int   `json:"candidates"`
	Paths      int   `json:"paths"`
	Hints      int   `json:"hints"`
	Unnamed    int   `json:"unnamed"`
	Deliveries int   `json:"deliveries"`
	Written    int64 `json:"written"`
}

type TreePage struct {
	// Comparison status is for the report. Only returned targets carry flags.
	NTFSOverlapIncomplete bool         `json:"ntfs_overlap_incomplete,omitempty"`
	AmbiguousObjects      []string     `json:"ambiguous_objects,omitempty"`
	ReportOnly            bool         `json:"report_only,omitempty"`
	ListOnly              bool         `json:"list_only,omitempty"`
	JobID                 string       `json:"job_id"`
	Status                string       `json:"status"`
	Selection             TreeQuery    `json:"selection"`
	Counts                TreeCounts   `json:"counts"`
	Rows                  int          `json:"rows"`
	Next                  int          `json:"next,omitempty"`
	Entries               []TreeEntry  `json:"entries"`
	Targets               []TreeTarget `json:"targets,omitempty"`
}

// Directory entries are virtual groups of confirmed paths, not evidence of
// independent directory inodes. A file name never denotes a local OS path.
type TreeEntry struct {
	Kind        string  `json:"kind"`
	Name        string  `json:"name,omitempty"`
	Candidates  int     `json:"candidates,omitempty"`
	Paths       int     `json:"paths,omitempty"`
	TargetIndex *int    `json:"target_index,omitempty"`
	Visibility  string  `json:"visibility,omitempty"`
	Hint        *f.Link `json:"hint,omitempty"`
}

type TreeTarget struct {
	SelectionExcluded bool `json:"selection_excluded,omitempty"`
	// True only for observed overlap with another deleted NTFS file key.
	NTFSOverlap bool `json:"ntfs_shared_mapping,omitempty"`
	// OriginalSHA256Result refers to a supplied whole-file reference.
	// It is independent of a receipt's output read-back verification.
	OriginalSHA256Result string   `json:"original_sha256_result"`
	AssumedZero          int64    `json:"inferred_zero_bytes,omitempty"`
	ID                   string   `json:"candidate_id"`
	Driver               string   `json:"driver"`
	Key                  *FileKey `json:"key,omitempty"`
	Status               string   `json:"status,omitempty"`
	Grade                string   `json:"grade"`
	Size                 int64    `json:"size"`
	Fragment             *Span    `json:"fragment,omitempty"`
	Receipts             int      `json:"receipts"`
	Written              int64    `json:"written"`
	Single               *Receipt `json:"single,omitempty"`
	Via                  string   `json:"via,omitempty"`
}

type treeRow struct {
	name, kind string
	at         int
	link       *f.Link
	folder     *folderCount
}
type folderCount struct{ last, candidates, paths int }
type delivered struct {
	count   int
	written int64
	first   *Receipt
}

// originalResult projects a recorded comparison, never a new content read.
// A successful export or a format-specific checksum is not a reference.
// Extension drivers can supply findings, so require the engine's checked
// digest, disposition and summary before reporting a match.
func originalResult(s Summary, x Candidate) string {
	if s.ListOnly || x.Grade == "listed" {
		return "not_checked"
	}
	if s.DigestChecks == 0 && len(s.UnmatchedSHA256) == 0 && x.CheckedSHA256 == "" {
		return "not_checked"
	}
	if s.DigestChecks <= 0 || s.DigestMatches < 0 || s.DigestMatches > s.DigestChecks || !job.ValidID(x.CheckedSHA256) {
		return "unavailable"
	}
	var result string
	for _, item := range x.Evidence {
		if item.Check != "original-sha256" {
			continue
		}
		if result != "" || item.Result == "" {
			return "unavailable"
		}
		result = item.Result
	}
	if result == "different" && x.Disposition == "withheld" && s.DigestChecks > s.DigestMatches {
		return "different"
	}
	if result != "matched" || s.DigestMatches == 0 {
		return "unavailable"
	}
	if x.Grade == "hypothesis" && x.Disposition == "hypothesis" && x.File != nil && x.AssumedZero > 0 && x.HypothesisSHA256 == x.CheckedSHA256 {
		return "hypothesis_matched"
	}
	if x.AssumedZero != 0 || x.HypothesisSHA256 != "" || x.Readable != x.Region.Length {
		return "unavailable"
	}
	if x.CarvedWhole() && x.Disposition == "complete" {
		return "matched"
	}
	if x.File != nil && x.Grade == "mapped" && x.Disposition == "mapped" && x.File.Size == x.Readable && x.File.Fragment == nil && !x.File.RequirePartial && x.File.Unresolved == "" && !catalog.HasAssumedZero(*x.File) {
		return "matched"
	}
	return "unavailable"
}

// QueryTree opens the job checkpoint only. It never opens the source or
// destination. Receipts describe the last committed verification.
func QueryTree(ctx context.Context, work, id string, q TreeQuery) (TreePage, error) {
	if err := ctx.Err(); err != nil {
		return TreePage{}, err
	}
	r, err := Query(work, id)
	if err != nil {
		return TreePage{}, err
	}
	return Browse(ctx, r, q)
}

// Browse projects a report without interpreting a recorded path as an OS
// pathname. The same Report can serve multiple consistent pages.
func Browse(ctx context.Context, r Report, q TreeQuery) (TreePage, error) {
	if err := ctx.Err(); err != nil {
		return TreePage{}, err
	}
	if q.Directory != "" && (q.Unplaced || !catalog.SafePath(q.Directory)) || !f.ValidText(q.Driver, 128) || !f.ValidText(q.Object, 1024) || q.Offset < 0 || q.Limit < 0 || q.Limit > 256 {
		return TreePage{}, ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 64
	}
	result := TreePage{AmbiguousObjects: r.Summary.AmbiguousObjects, ReportOnly: r.Summary.ReportOnly, ListOnly: r.Summary.ListOnly, JobID: r.Summary.JobID, Status: r.Summary.Status, Selection: q}
	review, err := reviewDeleted(ctx, r.Candidates, maxDeletedRanges)
	if err != nil {
		return TreePage{}, err
	}
	result.NTFSOverlapIncomplete = review.NTFSOverlapIncomplete
	counts := &result.Counts
	receipts := make(map[string]delivered)
	for i := range r.Receipts {
		rec := &r.Receipts[i]
		d := receipts[rec.CandidateID]
		if rec.CandidateID == "" || !safefs.DeliveryName(rec.File) || !rec.Verified || rec.Logical.Length < 0 || d.written > math.MaxInt64-rec.Logical.Length {
			return TreePage{}, ErrCorrupt
		}
		d.count++
		d.written += rec.Logical.Length
		if d.count == 1 {
			d.first = rec
		} else {
			d.first = nil
		}
		receipts[rec.CandidateID] = d
	}
	var rows []treeRow
	groups := make(map[string]*folderCount)
	ids := make(map[string]bool)
	prefix := ""
	if q.Directory != "" {
		prefix = q.Directory + "/"
	}
	for i := range r.Candidates {
		if err := ctx.Err(); err != nil {
			return TreePage{}, err
		}
		x := &r.Candidates[i]
		if x.ID == "" || ids[x.ID] {
			return TreePage{}, ErrCorrupt
		}
		ids[x.ID] = true
		if q.Driver != "" && x.Driver != q.Driver || q.Object != "" && (x.File == nil || x.File.Key.Object != q.Object) {
			continue
		}
		var links []f.Link
		if x.File != nil {
			links = x.File.Links
		}
		selected := false
		if q.Unplaced && len(links) == 0 {
			selected = true
			counts.Unnamed++
			kind := "unnamed"
			if x.File == nil {
				kind = "carved"
			}
			rows = append(rows, treeRow{at: i, kind: kind})
		}
		seen := make(map[string]bool)
		for j := range links {
			link := &links[j]
			if !catalog.Confirmed(*link) {
				if q.Unplaced {
					selected = true
					counts.Hints++
					rows = append(rows, treeRow{at: i, kind: "hint", name: link.Path, link: link})
				}
				continue
			}
			if q.Unplaced || !strings.HasPrefix(link.Path, prefix) || seen[link.Path] {
				continue
			}
			seen[link.Path] = true
			selected = true
			counts.Paths++
			name, _, deeper := strings.Cut(strings.TrimPrefix(link.Path, prefix), "/")
			if !deeper {
				rows = append(rows, treeRow{at: i, kind: "file", name: name, link: link})
				continue
			}
			g := groups[name]
			if g == nil {
				g = &folderCount{last: -1}
				groups[name] = g
				rows = append(rows, treeRow{kind: "directory", name: name, folder: g})
			}
			g.paths++
			if g.last != i {
				g.candidates++
				g.last = i
			}
		}
		if selected {
			counts.Candidates++
			d := receipts[x.ID]
			if counts.Written > math.MaxInt64-d.written {
				return TreePage{}, ErrCorrupt
			}
			counts.Deliveries += d.count
			counts.Written += d.written
		}
	}
	for id := range receipts {
		if !ids[id] {
			return TreePage{}, ErrCorrupt
		}
	}
	result.Rows = len(rows)
	if q.Offset > len(rows) {
		return TreePage{}, ErrRange
	}
	slices.SortStableFunc(rows, func(a, b treeRow) int {
		if d := cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.name, b.name)); d != 0 {
			return d
		}
		return cmp.Compare(r.Candidates[a.at].ID, r.Candidates[b.at].ID)
	})
	if err := ctx.Err(); err != nil {
		return TreePage{}, err
	}
	end := q.Offset + min(q.Limit, len(rows)-q.Offset)
	if end < len(rows) {
		result.Next = end
	}
	result.Entries = make([]TreeEntry, 0, end-q.Offset)
	indices := make(map[int]int)
	for _, row := range rows[q.Offset:end] {
		e := TreeEntry{Kind: row.kind, Name: row.name}
		if g := row.folder; g != nil {
			e.Paths = g.paths
			e.Candidates = g.candidates
		} else {
			idx, found := indices[row.at]
			if !found {
				x := r.Candidates[row.at]
				d := receipts[x.ID]
				t := TreeTarget{SelectionExcluded: x.SelectionExcluded, ID: x.ID, AssumedZero: x.AssumedZero, Grade: x.Grade, Size: x.Region.Length, Driver: x.Driver, Receipts: d.count, Written: d.written, Single: d.first}
				t.NTFSOverlap = review.overlaps(row.at)
				t.OriginalSHA256Result = originalResult(r.Summary, x)
				if x.File != nil {
					t.Key = &x.File.Key
					t.Status = x.File.Status
					t.Fragment = x.File.Fragment
				}
				if c := x.Correlation; c != nil && c.DeliverVia != "" && c.DeliverVia != x.ID {
					t.Via = c.DeliverVia
				}
				idx = len(result.Targets)
				indices[row.at] = idx
				result.Targets = append(result.Targets, t)
			}
			if row.link != nil {
				e.Visibility = row.link.Visibility
			}
			if row.kind == "hint" {
				e.Hint = row.link
				e.Name = ""
			}
			e.TargetIndex = &idx
		}
		result.Entries = append(result.Entries, e)
	}
	return result, nil
}
