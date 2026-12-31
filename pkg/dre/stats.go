package dre

import (
	"context"
	"math"

	"github.com/zorrozou/dre/internal/compare"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/safefs"
)

// JobStats describes the last saved checkpoint. Whole counts mapped and
// bounded whole deliveries, not independent original-file verification.
// Written includes raw data, indexes and trimmed copies. Ordinary receipt counts exclude them.
type JobStats struct {
	NTFSOverlapStats
	StopPhase      string          `json:"stop_phase,omitempty"`
	StopCode       string          `json:"stop_code,omitempty"`
	PreviewUsage   *PreviewUsage   `json:"preview_usage,omitempty"`
	ExportWorkers  int             `json:"export_workers,omitempty"`
	CopyLimit      *CopyLimit      `json:"copy_limit,omitempty"`
	TrimFiles      int             `json:"trim_files,omitempty"`
	TrimWritten    int64           `json:"trim_written,omitempty"`
	ScanProgress   *ScanProgress   `json:"scan_progress,omitempty"`
	FreeScan       *FreeScan       `json:"free_scan,omitempty"`
	CarveSelection *CarveSelection `json:"carve_selection,omitempty"`
	ReportOnly     bool            `json:"report_only,omitempty"`
	Preview        *Preview        `json:"preview,omitempty"`
	JobID          string          `json:"job_id"`
	Snapshot       string          `json:"snapshot"`
	Status         string          `json:"status"`
	Finished       bool            `json:"finished"`
	Publishing     bool            `json:"publication_in_progress,omitempty"`
	ListOnly       bool            `json:"list_only,omitempty"`
	Scanned        int64           `json:"scanned"`
	Unscanned      int64           `json:"unscanned"`
	Gaps           int             `json:"gaps"`
	GapBytes       int64           `json:"gap_bytes"`
	ReadBytes      int64           `json:"read_bytes"`

	IndexRefresh         *IndexRefresh `json:"index_refresh,omitempty"`
	IndexRegions         int           `json:"index_regions,omitempty"`
	IndexRegionBytes     int64         `json:"index_region_bytes,omitempty"`
	ReusedDiscoveryBytes int64         `json:"reused_discovery_bytes,omitempty"`
	ReusedMarkers        int           `json:"reused_markers,omitempty"`

	DeliveryTotals
	SelectionExcluded int                     `json:"selection_excluded,omitempty"`
	Withheld          int                     `json:"withheld"`
	RawFiles          int                     `json:"raw_files,omitempty"`
	RawWritten        int64                   `json:"raw_written,omitempty"`
	DigestChecks      int                     `json:"digest_checks,omitempty"`
	DigestMatches     int                     `json:"digest_matches,omitempty"`
	MissingDigests    int                     `json:"missing_digests,omitempty"`
	Ambiguous         int                     `json:"ambiguous_objects,omitempty"`
	Unmatched         int                     `json:"unmatched,omitempty"`
	Streams           int                     `json:"streams_checked,omitempty"`
	StreamRecords     int                     `json:"stream_records,omitempty"`
	Suppressed        int                     `json:"nested_report_only,omitempty"`
	Coalesced         int                     `json:"coalesced_deliveries,omitempty"`
	Conflicts         int                     `json:"format_conflicts,omitempty"`
	Drivers           map[string]DriverCounts `json:"by_driver"`
	Grades            map[string]int          `json:"by_grade"`
	Decisions         map[string]int          `json:"by_disposition"`
}

// DriverCounts keeps filesystem progress visible even for a negative probe.
// Multiple paths, stream records and block artifacts add no candidates.
type DriverCounts struct {
	RepeatedFragments int    `json:"repeated_fragments,omitempty"`
	RepeatedBytes     int64  `json:"repeated_bytes,omitempty"`
	TrimFiles         int    `json:"trim_files,omitempty"`
	TrimWritten       int64  `json:"trim_written,omitempty"`
	Status            string `json:"status,omitempty"`
	Issues            int    `json:"issues,omitempty"`
	Filtered          int    `json:"filtered,omitempty"`
	Candidates        int    `json:"candidates"`
	Delivered         int    `json:"delivered_candidates"`
	Receipts          int    `json:"receipts"`
	Written           int64  `json:"written"`
	Whole             int    `json:"whole"`
	SelectionExcluded int    `json:"selection_excluded,omitempty"`
	Withheld          int    `json:"withheld,omitempty"`
}

type snapshot struct {
	plan       *PlanSpec
	deleted    deletedReview
	stats      JobStats
	report     Report
	deliveries []DeliveryState
}

func readStats(ctx context.Context, work, id string) (snapshot, error) {
	if e := ctx.Err(); e != nil {
		return snapshot{}, e
	}
	var seal string
	st, e := engine.ReadSnapshot(work, id, &seal)
	if e != nil {
		return snapshot{}, e
	}
	return summarize(ctx, st, seal)
}

// QueryStats reads only the job directory. Results describe saved evidence,
// even if an image or previously verified output has since moved.
func QueryStats(ctx context.Context, work, id string) (JobStats, error) {
	p, e := readStats(ctx, work, id)
	return p.stats, e
}

func summarize(ctx context.Context, st *job.State, seal string) (snapshot, error) {
	rows, t, e := compare.Snapshot(ctx, st)
	if e != nil {
		return snapshot{}, e
	}
	r := st.Report
	s := r.Summary
	done := s.Status == "partial" || s.Status == "completed"
	if !job.ValidID(seal) || !job.ValidID(s.JobID) || !safefs.Name(s.Status) || done && (st.Phase != "done" || st.Pending != nil || st.Staging != nil) ||
		s.Scanned < 0 || s.Unscanned < 0 || s.ReadBytes < 0 || s.DigestMatches < 0 || s.DigestChecks < s.DigestMatches || s.DigestChecks > s.Candidates {
		return snapshot{}, ErrCorrupt
	}
	t.Written = s.Written
	a := JobStats{StopPhase: s.StopPhase, StopCode: s.StopCode, PreviewUsage: s.PreviewUsage, ExportWorkers: s.ExportWorkers, CopyLimit: s.CopyLimit, ScanProgress: s.ScanProgress, FreeScan: s.FreeScan, CarveSelection: s.CarveSelection, ReportOnly: s.ReportOnly, Preview: s.Preview, JobID: s.JobID, Snapshot: seal, Status: s.Status, Finished: done, Publishing: st.Staging != nil || st.Pending != nil || st.Batch != nil, ListOnly: s.ListOnly,
		IndexRefresh: s.IndexRefresh, IndexRegions: s.IndexRegions, IndexRegionBytes: s.IndexRegionBytes,
		Scanned: s.Scanned, Unscanned: s.Unscanned, ReadBytes: s.ReadBytes, ReusedDiscoveryBytes: s.ReusedDiscoveryBytes, ReusedMarkers: s.ReusedMarkers, Gaps: len(s.Gaps),
		DeliveryTotals: t, Withheld: s.Withheld, RawFiles: s.RawFiles, RawWritten: s.RawWritten, TrimFiles: s.TrimFiles, TrimWritten: s.TrimWritten,
		DigestChecks: s.DigestChecks, DigestMatches: s.DigestMatches, MissingDigests: len(s.UnmatchedSHA256),
		Ambiguous: len(s.AmbiguousObjects), Unmatched: len(s.Unmatched), Streams: s.StreamsChecked, StreamRecords: s.StreamRecords,
		Suppressed: s.SuppressedNested, Coalesced: s.Coalesced, Conflicts: s.Conflicts,
		Drivers: map[string]DriverCounts{}, Grades: map[string]int{}, Decisions: map[string]int{}}
	var last int64
	for _, g := range s.Gaps {
		if !g.Valid() || g.Offset < last || g.Length > math.MaxInt64-a.GapBytes {
			return snapshot{}, ErrCorrupt
		}
		a.GapBytes += g.Length
		last = g.End()
	}
	for _, p := range r.Filesystems {
		name := p.Driver.Name
		if !safefs.Name(name) || !safefs.Name(p.Status) || a.Drivers[name].Status != "" || p.Filtered < 0 {
			return snapshot{}, ErrCorrupt
		}
		a.Drivers[name] = DriverCounts{Status: p.Status, Issues: len(p.Issues), Filtered: p.Filtered, RepeatedFragments: p.RepeatedFragments, RepeatedBytes: p.RepeatedBytes}
	}
	streams, records := 0, 0
	for i := range r.Candidates {
		if e := ctx.Err(); e != nil {
			return snapshot{}, e
		}
		x := &r.Candidates[i]
		if !safefs.Name(x.Driver) || !safefs.Name(x.Grade) || !safefs.Name(x.Disposition) {
			return snapshot{}, ErrCorrupt
		}
		d := rows[i]
		c := a.Drivers[x.Driver]
		c.Candidates++
		if x.SelectionExcluded {
			c.SelectionExcluded++
			a.SelectionExcluded++
		}
		if d.Receipts > 0 {
			c.Delivered++
		}
		c.Receipts += d.Receipts
		c.Written += d.Written
		c.TrimFiles += d.TrimFiles
		c.TrimWritten += d.TrimWritten
		if d.Whole {
			c.Whole++
		}
		if x.Disposition == "withheld" {
			c.Withheld++
		}
		if x.Stream != nil {
			streams++
			records += len(x.Stream.Records)
		}
		a.Drivers[x.Driver] = c
		a.Grades[x.Grade]++
		a.Decisions[x.Disposition]++
	}
	if a.SelectionExcluded != s.SelectionExcluded || a.Decisions["withheld"] != s.Withheld || streams != s.StreamsChecked || records != s.StreamRecords {
		return snapshot{}, ErrCorrupt
	}
	review, e := reviewDeleted(ctx, r.Candidates, maxDeletedRanges)
	if e != nil {
		return snapshot{}, e
	}
	a.NTFSOverlapStats = review.NTFSOverlapStats
	plan := st.Plan
	return snapshot{plan: &plan, stats: a, report: r, deliveries: rows, deleted: review}, nil
}
