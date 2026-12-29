package dre

import (
	"context"
	"strings"

	"github.com/zorrozou/dre/internal/job"
)

// ReceiptQuery selects exact content digests of committed ordinary outputs.
// Offsets count matching receipts, including repeated and partial ones.
// Use the first page's snapshot to pin all subsequent pages.
type ReceiptQuery struct {
	SHA256   string `json:"sha256"`
	Snapshot string `json:"snapshot,omitempty"`
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"`
}

// ReceiptMatch describes one recorded write. File is a delivery name, not
// an original path. Original refers only to checks by the producing job.
// A partial or inferred result keeps that status even if the digest matches.
type ReceiptMatch struct {
	CandidateID     string       `json:"candidate_id"`
	Driver          string       `json:"driver"`
	File            string       `json:"file"`
	Logical         Span         `json:"logical"`
	CandidateLength int64        `json:"candidate_length"`
	LimitedFrom     int64        `json:"limited_from,omitempty"`
	Original        string       `json:"original"`
	NTFSOverlap     bool         `json:"ntfs_shared_mapping,omitempty"`
	RepeatedBytes   int64        `json:"repeated_bytes,omitempty"`
	PrefixLimit     *PrefixLimit `json:"prefix_limit,omitempty"`
	DeliveryState
}

// ReceiptPage describes a single historical checkpoint. Matched and
// WholeMatches count all pages. Only ordinary read-back receipts participate.
// Nothing here asserts that an output still exists, or revalidates its bytes.
type ReceiptPage struct {
	JobID                 string         `json:"job_id"`
	Snapshot              string         `json:"snapshot"`
	SHA256                string         `json:"receipt_sha256"`
	Status                string         `json:"status"`
	Finished              bool           `json:"finished"`
	Publishing            bool           `json:"publication_in_progress,omitempty"`
	ReportOnly            bool           `json:"report_only,omitempty"`
	ListOnly              bool           `json:"list_only,omitempty"`
	StopCode              string         `json:"stop_code,omitempty"`
	CheckedNow            bool           `json:"checked_now"`
	Ordinary              int            `json:"ordinary_receipts"`
	ExcludedRaw           int            `json:"excluded_raw_files,omitempty"`
	ExcludedTrim          int            `json:"excluded_trim_files,omitempty"`
	NTFSOverlapIncomplete bool           `json:"ntfs_overlap_incomplete,omitempty"`
	Matched               int            `json:"matched"`
	WholeMatches          int            `json:"whole_matches"`
	Offset                int            `json:"offset"`
	Next                  int            `json:"next,omitempty"`
	Rows                  []ReceiptMatch `json:"rows"`
}

// QueryReceipts reads only a trusted job directory. For a current check,
// verify the output independently. A missing digest says nothing about
// withheld candidates, unfinished exports, raw blocks or trimmed copies.
func QueryReceipts(ctx context.Context, work, id string, q ReceiptQuery) (ReceiptPage, error) {
	if err := ctx.Err(); err != nil {
		return ReceiptPage{}, err
	}
	if len(q.SHA256) != 64 {
		return ReceiptPage{}, ErrRange
	}
	q.SHA256 = strings.ToLower(q.SHA256)
	if !job.ValidID(q.SHA256) || q.Limit < 0 || q.Limit > 256 || q.Offset < 0 ||
		q.Snapshot != "" && !job.ValidID(q.Snapshot) || q.Offset > 0 && q.Snapshot == "" {
		return ReceiptPage{}, ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 64
	}
	p, err := readStats(ctx, work, id)
	if err != nil {
		return ReceiptPage{}, err
	}
	if q.Snapshot != "" && q.Snapshot != p.stats.Snapshot {
		return ReceiptPage{}, ErrIdentity
	}
	return p.receipts(ctx, q)
}

func (p snapshot) receipts(ctx context.Context, q ReceiptQuery) (ReceiptPage, error) {
	s := p.stats
	a := ReceiptPage{JobID: s.JobID, Snapshot: s.Snapshot, SHA256: q.SHA256, Status: s.Status, Finished: s.Finished,
		Publishing: s.Publishing, ReportOnly: s.ReportOnly, ListOnly: s.ListOnly, StopCode: s.StopCode,
		Ordinary: len(p.report.Receipts), ExcludedRaw: s.RawFiles, ExcludedTrim: s.TrimFiles, NTFSOverlapIncomplete: s.NTFSOverlapIncomplete,
		Offset: q.Offset, Rows: make([]ReceiptMatch, 0, q.Limit)}
	// readStats checks each receipt, including the read-back flag, digest,
	// delivery name, extent accounting and consistency with its candidate.
	// Keep only the index into that validated snapshot. No access to File.
	index := make(map[string]int, len(p.report.Candidates))
	for i := range p.report.Candidates {
		if err := ctx.Err(); err != nil {
			return ReceiptPage{}, err
		}
		index[p.report.Candidates[i].ID] = i
	}
	for _, r := range p.report.Receipts {
		if err := ctx.Err(); err != nil {
			return ReceiptPage{}, err
		}
		if r.SHA256 != q.SHA256 {
			continue
		}
		i, ok := index[r.CandidateID]
		if !ok || i >= len(p.deliveries) || !r.Verified {
			return ReceiptPage{}, ErrCorrupt
		}
		d := p.deliveries[i]
		a.Matched++
		if d.Whole {
			a.WholeMatches++
		}
		if a.Matched <= q.Offset || len(a.Rows) >= q.Limit {
			continue
		}
		c := &p.report.Candidates[i]
		row := ReceiptMatch{CandidateID: c.ID, Driver: c.Driver, File: r.File, Logical: r.Logical, CandidateLength: c.Region.Length,
			LimitedFrom: r.LimitedFrom, Original: originalResult(p.report.Summary, *c), DeliveryState: d,
			NTFSOverlap: p.deleted.overlaps(i), PrefixLimit: c.PrefixLimit}
		if c.File != nil {
			row.RepeatedBytes = c.File.RepeatedBytes
		}
		a.Rows = append(a.Rows, row)
	}
	if len(a.Rows) > 0 && q.Offset+len(a.Rows) < a.Matched {
		a.Next = q.Offset + len(a.Rows)
	}
	if err := ctx.Err(); err != nil {
		return ReceiptPage{}, err
	}
	return a, nil
}
