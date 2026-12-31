package dre

import (
	"context"
	"encoding/hex"
	"sort"
	"strings"

	"github.com/zorrozou/dre/pkg/names"
)

// DirectoryTreeQuery pages through diagnostic evidence only. It is not a
// directory grant and cannot select objects for a recovery job.
type DirectoryTreeQuery struct {
	Filter  *DirectoryHintFilter `json:"filter,omitempty"`
	Offset  int                  `json:"offset,omitempty"`
	Limit   int                  `json:"limit,omitempty"`
	Summary bool                 `json:"summary,omitempty"`
}

type DirectoryTreePage struct {
	// Present only for an explicitly checked saved diagnostic.
	Snapshot string `json:"snapshot,omitempty"`
	// A subset of the kind counts. These names lack an indexed record.
	UntrackedNames int `json:"untracked_names,omitempty"`
	// SourceRows is present on filtered pages. Remaining counters describe
	// matching rows and all evidence supporting those rows, before paging.
	SourceRows    *int               `json:"source_rows,omitempty"`
	JobID         string             `json:"job_id"`
	Status        string             `json:"status"`
	Rows          int                `json:"rows"`
	Directories   int                `json:"directories"`
	FileNames     int                `json:"file_names"`
	UnknownNames  int                `json:"unknown_names,omitempty"`
	Observations  int                `json:"observations"`
	DistinctNames int                `json:"distinct_names"`
	Generated     int                `json:"generated"`
	Detached      int                `json:"detached"`
	Next          int                `json:"next,omitempty"`
	Entries       []DirectoryTreeRow `json:"entries,omitempty"`
}

// DisplayPath can contain generated components. References are zero-based
// indexes into the saved DirectoryReport. No row establishes file ownership.
type DirectoryTreeRow struct {
	Kind        string `json:"kind"`
	Object      string `json:"object"`
	Parent      string `json:"parent,omitempty"`
	State       string `json:"state"`
	DisplayPath string `json:"display_path"`
	NameSource  string `json:"name_source"`
	Detached    bool   `json:"detached,omitempty"`
	PageRefs    []int  `json:"page_refs,omitempty"`
	EntryRefs   []int  `json:"entry_refs,omitempty"`
}

type directoryNode struct {
	// A local walk serial marks one path. The nodes are private to this
	// query and there are at most 32768 rows, so the serial cannot wrap.
	walk        int
	folderMatch bool
	row         DirectoryTreeRow
	conflict    bool
	label       string
}
type directoryIdentity struct {
	parent, object, kind, raw, target string
}

func QueryDirectoryTree(ctx context.Context, work, id string, q DirectoryTreeQuery) (DirectoryTreePage, error) {
	if e := ctx.Err(); e != nil {
		return DirectoryTreePage{}, e
	}
	if q.Filter.hasGap() {
		return DirectoryTreePage{}, ErrRange
	}
	r, e := Query(work, id)
	if e != nil {
		return DirectoryTreePage{}, e
	}
	return BrowseDirectories(ctx, r, q)
}

func directoryIdentifier(s string) bool {
	p, ok := (names.Path{}).Child(s)
	return len(s) <= 128 && ok && p.Exact()
}

// BrowseDirectories uses current allocation only as a label. It never
// fills an absent generation from a live file or uses a name for I/O.
func BrowseDirectories(ctx context.Context, r Report, q DirectoryTreeQuery) (DirectoryTreePage, error) {
	return browseDirectories(ctx, r, q, nil, nil)
}

// A trace is populated only by the same bounded walk used for a tree
// page. Do not stop on the selected row. Later rows may still invalidate
// the report or exhaust the common path budget.
func browseDirectories(ctx context.Context, r Report, q DirectoryTreeQuery, traces map[int]*DirectoryEntryDetail, coverage *directoryCoverageIndex) (DirectoryTreePage, error) {
	var out DirectoryTreePage
	if e := ctx.Err(); e != nil {
		return out, e
	}
	if q.Limit < 0 || q.Limit > 256 || q.Offset < 0 || q.Summary && (q.Limit != 0 || q.Offset != 0) {
		return out, ErrRange
	}
	filter, err := normalizeDirectoryFilter(q.Filter)
	if err != nil {
		return out, err
	}
	wantGap := filter.hasGap()
	wanted := directoryGapKey{filter.GapTarget, filter.GapReason, filter.GapObject}
	if q.Limit == 0 {
		q.Limit = 64
	}
	d := r.Directories
	if d == nil || len(r.Candidates) != 0 || len(r.Receipts) != 0 {
		return out, ErrGrant
	}
	if len(d.Pages)+len(d.Entries) > 32768 {
		return out, ErrBudget
	}
	nodes := map[string]*directoryNode{}
	var order []string
	for i, p := range d.Pages {
		if !directoryIdentifier(p.Owner) || p.Parent != "" && !directoryIdentifier(p.Parent) {
			return out, ErrCorrupt
		}
		n := nodes[p.Owner]
		if n == nil {
			n = &directoryNode{row: DirectoryTreeRow{Kind: "directory", Object: p.Owner, State: p.State}}
			nodes[p.Owner] = n
			order = append(order, p.Owner)
		}
		if p.State != n.row.State || len(n.row.PageRefs) != 0 && p.Generation != d.Pages[n.row.PageRefs[0]].Generation {
			n.conflict = true
		}
		n.row.PageRefs = append(n.row.PageRefs, i)
		if p.Parent != "" {
			if n.row.Parent != "" && p.Parent != n.row.Parent {
				n.conflict = true
			}
			n.row.Parent = p.Parent
		}
	}
	// Collapse the same (parent, inode, raw name, kind, target state) only.
	// Keep aliases and identical display labels with different bytes distinct.
	grouped := map[directoryIdentity]int{}
	// Remember the row by original observation, including later
	// references which collapsed into an earlier name.
	anchor := -1
	if filter.GapOf != nil && *filter.GapOf >= len(d.Entries) {
		return out, ErrRange
	}
	var namesSeen []DirectoryTreeRow
	var labels []string
	for i, x := range d.Entries {
		if i&255 == 0 {
			if e := ctx.Err(); e != nil {
				return out, e
			}
		}
		if x.Page < 0 || x.Page >= len(d.Pages) || len(x.NameHex) > 510 || !directoryIdentifier(x.Object) || x.Kind != "file" && x.Kind != "directory" && !(x.Kind == "unknown" && x.Slot != nil && x.Slot.Unused != nil && x.Evidence == "slack" && (x.Target == "deleted" || x.Target == "untracked")) {
			return out, ErrCorrupt
		}
		if x.Target == "untracked" {
			if x.Slot == nil || x.Slot.Unused == nil || x.Slot.UntrackedRecord == nil || !x.Slot.UntrackedRecord.Valid() || x.Evidence != "slack" || nodes[x.Object] != nil || d.Pages[x.Page].Kind != "leaf-data" {
				return out, ErrCorrupt
			}
		} else if x.Slot != nil && x.Slot.UntrackedRecord != nil {
			return out, ErrCorrupt
		}
		b, e := hex.DecodeString(x.NameHex)
		p, ok := (names.Path{}).Child(string(b))
		if e != nil || !ok || p.String() != x.Display || hex.EncodeToString(b) != x.NameHex {
			return out, ErrCorrupt
		}
		parent := d.Pages[x.Page].Owner
		key := directoryIdentity{parent, x.Object, x.Kind, x.NameHex, x.Target}
		ix, found := grouped[key]
		if filter.GapOf != nil && *filter.GapOf == i {
			anchor = len(namesSeen)
			if found {
				anchor = ix
			}
		}
		if found {
			namesSeen[ix].EntryRefs = append(namesSeen[ix].EntryRefs, i)
			continue
		}
		grouped[key] = len(namesSeen)
		namesSeen = append(namesSeen, DirectoryTreeRow{Kind: x.Kind, Object: x.Object, Parent: parent, State: x.Target, NameSource: "observed", EntryRefs: []int{i}})
		labels = append(labels, x.Display)
	}
	out.JobID = r.Summary.JobID
	out.Status = r.Summary.Status
	out.Observations = len(d.Entries)
	out.DistinctNames = len(namesSeen)
	if q.Filter != nil {
		out.Observations = 0
		out.DistinctNames = 0
		out.SourceRows = new(int)
	}
	for i, x := range namesSeen {
		n := nodes[x.Object]
		if x.Kind != "directory" || n == nil || n.row.Parent != x.Parent {
			continue
		}
		if n.label != "" {
			n.conflict = true
		}
		n.label = labels[i]
		n.row.EntryRefs = append(n.row.EntryRefs, x.EntryRefs...)
	}
	for _, id := range order {
		n := nodes[id]
		switch {
		case n.conflict:
			n.label = "[directory-" + id + "]"
			n.row.NameSource = "conflict"
			n.row.EntryRefs = nil
			n.row.Parent = ""
		case n.row.Parent == id && n.row.State == "active":
			n.label = "."
			n.row.NameSource = "root"
			n.row.EntryRefs = nil
		case n.label == "":
			n.label = "[directory-" + id + "]"
			n.row.NameSource = "generated"
		default:
			n.row.NameSource = "observed"
			if filter.FolderContains != "" {
				// One resolved directory identity groups only identical raw names.
				// Compute this once, not once per descendant.
				n.folderMatch = hintContains(d.Entries[n.row.EntryRefs[0]].NameHex, filter.FolderContains)
			}
		}
	}
	// Follow at most 128 parents per displayed row. A cycle or absent
	// parent leaves the row detached, never attached to an arbitrary root.
	var rows []DirectoryTreeRow
	// Start at the end so each visible ancestor takes one slot, with no
	// per-row growth or reversal. Only matched rows or traces retain text.
	var components [129]string
	walk := 0
	bytesLeft := 32 << 20
	emit := func(row DirectoryTreeRow, label string, selectGap bool) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		var trace *DirectoryEntryDetail
		if !selectGap && len(traces) != 0 {
			for _, i := range row.EntryRefs {
				if trace = traces[i]; trace != nil {
					break
				}
			}
		}
		tracing := trace != nil
		if tracing {
			if trace.Observations != 0 || row.NameSource != "observed" {
				return ErrCorrupt
			}
			trace.Observations = len(row.EntryRefs)
		}
		walk++
		first := len(components) - 1
		components[first] = label
		id := row.Parent
		if len(row.PageRefs) != 0 {
			nodes[row.Object].walk = walk
		}
		row.Detached = row.NameSource != "root"
		chain := directoryChain{generated: row.NameSource == "generated"}
		size := len(label)
		var stop, object, unnamed, last string
		for row.Detached && id != "" && first > 0 {
			n := nodes[id]
			if n == nil {
				stop, object = "missing-owner", id
				break
			}
			if n.walk == walk {
				stop, object = "cycle", id
				chain.cycle = true
				break
			}
			n.walk = walk
			if n.row.NameSource == "root" {
				stop = "root"
				if tracing {
					trace.addOwner(d, n)
				}
				chain.under = chain.under || id == filter.Under
				row.Detached = false
				break
			}
			if size+1+len(n.label) > 4096 {
				stop, object = "length", id
				break
			}
			if tracing {
				trace.addOwner(d, n)
			}
			last = id
			if n.row.NameSource == "conflict" {
				stop, object = "conflict", id
			}
			// Only count owners represented in this bounded path. An
			// ambiguous page cannot serve as the requested ancestor.
			if id == filter.Under && n.row.NameSource != "conflict" {
				chain.under = true
			}
			chain.folder = chain.folder || n.folderMatch
			if n.row.NameSource == "generated" {
				chain.generated = true
				if unnamed == "" {
					unnamed = id
				}
			}
			first--
			components[first] = n.label
			size += 1 + len(n.label)
			id = n.row.Parent
		}
		if stop == "" && row.Detached {
			if id == "" {
				stop = "missing-parent"
			} else {
				stop, object = "depth", id
			}
		}
		if selectGap {
			// This extra bounded walk establishes the predicate only. The
			// normal walk below still checks and charges every row once.
			wanted = classifyGap(row, d, chain.kind(row.Detached), stop, object, unnamed, last)
			return nil
		}
		// Enforce the common limit on the complete, unfiltered display,
		// even for summaries, excluded names and individual lookups.
		bytesLeft -= size
		if bytesLeft < 0 {
			return ErrBudget
		}
		if tracing {
			trace.DisplayPath = strings.Join(components[first:], "/")
			trace.Chain = chain.kind(row.Detached)
			trace.Stop = stop
			trace.StopObject = object

			// Multiple references to a single resolved identity share the walk,
			// but the raw records may have different locations or evidence.
			if len(traces) > 1 {
				for _, i := range row.EntryRefs {
					other := traces[i]
					if other == nil || other == trace {
						continue
					}
					if other.Observations != 0 {
						return ErrCorrupt
					}
					entry := other.Entry
					*other = *trace
					other.EntryRef = i
					other.Entry = entry
				}
			}
		}

		// Resolve and validate the entire tree before applying the local
		// predicate. Filtering must never remove a competing parent or
		// turn a generated path into an observed one.
		var gap directoryGapKey
		if wantGap || coverage != nil {
			gap = classifyGap(row, d, chain.kind(row.Detached), stop, object, unnamed, last)
		}
		if out.SourceRows != nil {
			(*out.SourceRows)++
			if wantGap && (wanted.target == "" || gap != wanted) {
				return nil
			}
			if !filter.matches(row, d, chain) {
				return nil
			}
			out.Observations += len(row.EntryRefs)
			if len(row.EntryRefs) > 0 {
				out.DistinctNames++
			}
		}
		if coverage != nil {
			if err := coverage.add(row, d, filter, chain.kind(row.Detached), gap); err != nil {
				return err
			}
		}
		if row.State == "untracked" {
			out.UntrackedNames++
		}
		if row.Detached {
			out.Detached++
		}
		if row.NameSource == "generated" || row.NameSource == "conflict" {
			out.Generated++
		}
		if row.Kind == "directory" {
			out.Directories++
		} else if row.Kind == "unknown" {
			out.UnknownNames++
		} else {
			out.FileNames++
		}
		out.Rows++
		if !q.Summary {
			row.DisplayPath = strings.Join(components[first:], "/")
			rows = append(rows, row)
		}
		return nil
	}
	// A directory name can be represented by the resolved page owner.
	// Resolve the selected row exactly as it will be emitted. In particular
	// owner state, cycle detection, and the observed target are distinct.
	owner := func(row DirectoryTreeRow) *directoryNode {
		n := nodes[row.Object]
		if row.Kind == "directory" && n != nil && n.row.Parent == row.Parent && n.row.NameSource == "observed" {
			return n
		}
		return nil
	}
	if filter.GapOf != nil {
		if anchor < 0 {
			return DirectoryTreePage{}, ErrRange
		}
		row, label := namesSeen[anchor], labels[anchor]
		if n := owner(row); n != nil {
			row, label = n.row, n.label
		}
		if e := emit(row, label, true); e != nil {
			return DirectoryTreePage{}, e
		}
	}
	for _, id := range order {
		n := nodes[id]
		if e := emit(n.row, n.label, false); e != nil {
			return DirectoryTreePage{}, e
		}
	}
	for i, row := range namesSeen {
		if owner(row) != nil {
			continue
		}
		if e := emit(row, labels[i], false); e != nil {
			return DirectoryTreePage{}, e
		}
	}
	if e := ctx.Err(); e != nil {
		return DirectoryTreePage{}, e
	}

	if q.Summary || q.Offset >= out.Rows {
		return out, nil
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.DisplayPath != b.DisplayPath {
			return a.DisplayPath < b.DisplayPath
		}
		if a.Parent != b.Parent {
			return a.Parent < b.Parent
		}
		return a.Object < b.Object
	})
	if e := ctx.Err(); e != nil {
		return DirectoryTreePage{}, e
	}
	stop := min(q.Offset+q.Limit, len(rows))
	out.Entries = append([]DirectoryTreeRow(nil), rows[q.Offset:stop]...)
	if stop < len(rows) {
		out.Next = stop
	}
	return out, nil
}
