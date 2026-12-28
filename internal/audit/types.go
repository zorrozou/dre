// Package audit rechecks the ordinary output directory of a finished
// recovery. It never opens a recovery source or modifies an output or job.
package audit

import c "github.com/zorrozou/dre/internal/contracts"

const MaxDetails = 256
const MaxExamples = 16

// Options binds a report snapshot to a verification pass. By default
// inspect all receipts, returning only counters and bounded exceptions.
type Options struct {
	Snapshot string `json:"snapshot"`
	Offset   int    `json:"offset,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	MaxBytes int64  `json:"max_bytes,omitempty"`
	Details  bool   `json:"details,omitempty"`
}

// Entry contains identifiers and counts, never body bytes, arbitrary names
// found on disk or a digest of unknown replacement content.
type Entry struct {
	Index       int    `json:"index"`
	Kind        string `json:"kind"`
	CandidateID string `json:"candidate_id"`
	File        string `json:"file"`
	Logical     c.Span `json:"logical"`
	Status      string `json:"status"`
	ReadBytes   int64  `json:"read_bytes"`
}

type Result struct {
	JobID         string         `json:"job_id"`
	Snapshot      string         `json:"snapshot"`
	Status        string         `json:"status"`
	AllVerified   bool           `json:"all_verified"`
	Total         int            `json:"total"`
	TotalBytes    int64          `json:"total_bytes"`
	Offset        int            `json:"offset"`
	Checked       int            `json:"checked"`
	CheckedBytes  int64          `json:"checked_bytes"`
	ReadBytes     int64          `json:"read_bytes"`
	Matched       int            `json:"matched"`
	MatchedBytes  int64          `json:"matched_bytes"`
	ByKind        map[string]int `json:"by_kind"`
	Issues        map[string]int `json:"issues"`
	Examples      []Entry        `json:"examples,omitempty"`
	OmittedIssues int            `json:"omitted_issues,omitempty"`
	Items         []Entry        `json:"items,omitempty"`
	Stop          string         `json:"stop,omitempty"`
	Next          *int           `json:"next_offset,omitempty"`
	NextBytes     int64          `json:"next_bytes,omitempty"`
}
