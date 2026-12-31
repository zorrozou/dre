package dre

import (
	"cmp"
	"context"
	"slices"
)

// DirectoryCoverageQuery requests counts for observed names and, if
// Limit is positive, up to 32 groups of incomplete parent chains.
// Offset skips groups in that same order. Keep the snapshot and filter
// fixed across pages. Totals cover all the matched rows on every page.
type DirectoryCoverageQuery struct {
	Offset int                  `json:"offset,omitempty"`
	Filter *DirectoryHintFilter `json:"filter,omitempty"`
	Limit  int                  `json:"limit,omitempty"`
}

func (q DirectoryCoverageQuery) valid(pin string) bool {
	return q.Limit >= 0 && q.Limit <= 32 && q.Offset >= 0 && (q.Offset == 0 || q.Limit > 0) && (pin != "" || q.Offset == 0 && !q.Filter.hasGap())
}

// DirectoryCoverage measures the evidence in a single saved diagnostic.
// Its denominator is observed name identities, never files recovered or
// the original size of the namespace. Whole-report omissions are unfiltered.
type DirectoryCoverage struct {
	JobID            string               `json:"job_id"`
	Snapshot         string               `json:"snapshot"`
	Status           string               `json:"status"`
	Driver           string               `json:"driver"`
	DriverVersion    string               `json:"driver_version"`
	DiagnosticOnly   bool                 `json:"diagnostic_only"`
	ReportStatus     string               `json:"report_status"`
	ProbeMatched     bool                 `json:"probe_matched"`
	ProbeUnsupported bool                 `json:"probe_unsupported"`
	ReportSuppressed int64                `json:"report_suppressed_names"`
	ReportUnmatched  int64                `json:"report_unmatched_leaves"`
	ReportUnreadable int64                `json:"report_unreadable_blocks"`
	ReportIssues     int                  `json:"report_issues"`
	MatchedRows      int                  `json:"matched_rows"`
	WithoutName      int                  `json:"rows_without_observation"`
	Names            int                  `json:"observed_names"`
	Observations     int                  `json:"observations"`
	Groups           []DirectoryNameCount `json:"groups,omitempty"`
	GapGroups        int                  `json:"gap_groups"`
	Gaps             []DirectoryGap       `json:"gaps,omitempty"`
}

// DirectoryNameCount counts distinct rows. Multiple references to the
// same raw name, owner, object, kind and target contribute one name.
// Target is the record classification, not a directory page's state.
type DirectoryNameCount struct {
	Target       string `json:"target"`
	Kind         string `json:"kind"`
	Names        int    `json:"names"`
	Observations int    `json:"observations"`
	Rooted       int    `json:"rooted"`
	Gapped       int    `json:"gapped"`
	Detached     int    `json:"detached"`
}

// DirectoryGap assigns each incomplete name once. A detached path uses
// its stop reason. For a gapped path use the closest unnamed ancestor.
// ExampleRef is a zero-based observation reference in this snapshot.
type DirectoryGap struct {
	Target       string `json:"target"`
	Reason       string `json:"reason"`
	Object       string `json:"object"`
	Names        int    `json:"names"`
	Observations int    `json:"observations"`
	ExampleRef   int    `json:"example_ref"`
}

type directoryGapKey struct{ target, reason, object string }

// Both aggregation and membership use the same decision. Unnamed
// owner rows do not contribute a name to any gap. A stop before the
// root takes precedence over a missing intermediate label.
func classifyGap(row DirectoryTreeRow, d *DirectoryReport, chain, reason, object, unnamed, last string) directoryGapKey {
	if len(row.EntryRefs) == 0 || chain == "rooted" {
		return directoryGapKey{}
	}
	if chain == "gapped" {
		reason, object = "missing-name", unnamed
	} else if reason == "missing-parent" {
		object = last
	}
	return directoryGapKey{d.Entries[row.EntryRefs[0]].Target, reason, object}
}

type directoryCoverageIndex struct {
	groups map[[2]string]*DirectoryNameCount
	gaps   map[directoryGapKey]*DirectoryGap
}

func (idx *directoryCoverageIndex) add(row DirectoryTreeRow, d *DirectoryReport, filter DirectoryHintFilter, chain string, k directoryGapKey) error {
	if len(row.EntryRefs) == 0 {
		return nil
	}
	pick := -1
	for _, ref := range row.EntryRefs {
		if filter.Evidence == "" || filter.Evidence == d.Entries[ref].Evidence {
			pick = ref
			break
		}
	}
	if pick < 0 {
		return ErrCorrupt
	}
	e := d.Entries[pick]
	switch e.Target {
	case "allocated", "deleted", "untracked":
	default:
		return ErrCorrupt
	}
	key := [2]string{e.Target, e.Kind}
	g := idx.groups[key]
	if g == nil {
		g = &DirectoryNameCount{Target: e.Target, Kind: e.Kind}
		idx.groups[key] = g
	}
	g.Names++
	g.Observations += len(row.EntryRefs)
	switch chain {
	case "rooted":
		g.Rooted++
		return nil
	case "gapped":
		g.Gapped++
	case "detached":
		g.Detached++
	default:
		return ErrCorrupt
	}
	if k.target != e.Target || k.object == "" || k.reason == "" || k.reason == "root" {
		return ErrCorrupt
	}

	gap := idx.gaps[k]
	if gap == nil {
		gap = &DirectoryGap{Target: k.target, Reason: k.reason, Object: k.object, ExampleRef: pick}
		idx.gaps[k] = gap
	}
	gap.Names++
	gap.Observations += len(row.EntryRefs)
	gap.ExampleRef = min(gap.ExampleRef, pick)
	return nil
}

// QueryDirectoryCoverage checks the checkpoint once. An empty pin requests
// its current version unless a gap or a nonzero offset is selected.
// Pin subsequent queries to the returned Snapshot.
func QueryDirectoryCoverage(ctx context.Context, work, id, pin string, q DirectoryCoverageQuery) (DirectoryCoverage, error) {
	return defaultEngine().QueryDirectoryCoverage(ctx, work, id, pin, q)
}

// QueryDirectoryCoverage also accepts inspectors registered with e.
func (e *Engine) QueryDirectoryCoverage(ctx context.Context, work, id, pin string, q DirectoryCoverageQuery) (DirectoryCoverage, error) {
	if err := ctx.Err(); err != nil {
		return DirectoryCoverage{}, err
	}
	if !q.valid(pin) {
		return DirectoryCoverage{}, ErrRange
	}
	r, seal, err := e.readDirectorySnapshot(ctx, work, id, pin)
	if err != nil {
		return DirectoryCoverage{}, err
	}
	return summarizeDirectoryCoverage(ctx, r, seal, q)
}

func summarizeDirectoryCoverage(ctx context.Context, r Report, seal string, q DirectoryCoverageQuery) (DirectoryCoverage, error) {
	var empty DirectoryCoverage
	if !q.valid(seal) {
		return empty, ErrRange
	}
	index := directoryCoverageIndex{groups: make(map[[2]string]*DirectoryNameCount), gaps: make(map[directoryGapKey]*DirectoryGap)}
	page, err := browseDirectories(ctx, r, DirectoryTreeQuery{Filter: q.Filter, Summary: true}, nil, &index)
	if err != nil {
		return empty, err
	}
	d := r.Directories
	out := DirectoryCoverage{JobID: page.JobID, Snapshot: seal, Status: page.Status, Driver: d.Driver.Name, DriverVersion: d.Driver.Version, DiagnosticOnly: true,
		ReportStatus: d.Status, ProbeMatched: d.Probe.Matched, ProbeUnsupported: d.Probe.Unsupported != "", ReportSuppressed: d.Suppressed, ReportUnmatched: d.Unmatched, ReportUnreadable: d.Unreadable, ReportIssues: len(d.Issues),
		MatchedRows: page.Rows, Names: page.DistinctNames, Observations: page.Observations, WithoutName: page.Rows - page.DistinctNames, GapGroups: len(index.gaps)}
	names, refs, missing := 0, 0, 0
	for _, g := range index.groups {
		names += g.Names
		refs += g.Observations
		missing += g.Gapped + g.Detached
		out.Groups = append(out.Groups, *g)
	}
	if names != out.Names || refs != out.Observations || out.WithoutName < 0 {
		return empty, ErrCorrupt
	}
	slices.SortFunc(out.Groups, func(a, b DirectoryNameCount) int {
		return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Kind, b.Kind))
	})
	var gaps []DirectoryGap
	for _, g := range index.gaps {
		missing -= g.Names
		if q.Limit > 0 && q.Offset < out.GapGroups {
			gaps = append(gaps, *g)
		}
	}
	if missing != 0 {
		return empty, ErrCorrupt
	}
	slices.SortFunc(gaps, func(a, b DirectoryGap) int {
		return cmp.Or(cmp.Compare(b.Names, a.Names), cmp.Compare(a.Target, b.Target), cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Object, b.Object))
	})
	// Bound the start before adding the limit, even on 32-bit hosts.
	start := min(q.Offset, len(gaps))
	out.Gaps = slices.Clone(gaps[start:min(start+q.Limit, len(gaps))])
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return out, nil
}
