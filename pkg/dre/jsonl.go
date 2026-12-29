package dre

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
)

// JSONLQuery selects saved candidates, not paths, evidence items or files.
// Snapshot optionally pins a previous page. Offset counts filtered rows.
type JSONLQuery struct {
	// SelectedOnly restricts rows to a completed selector job's explicit
	// candidate or object IDs. Withheld matches remain visible. Page-level
	// statistics and the snapshot checksum still refer to the whole job.
	SelectedOnly bool   `json:"selected_only,omitempty"`
	Driver       string `json:"driver,omitempty"`
	Grade        string `json:"grade,omitempty"`
	Offset       int    `json:"offset"`
	Limit        int    `json:"limit"`
	Snapshot     string `json:"snapshot,omitempty"`
}

type pageHeader struct {
	Event    string     `json:"event"`
	Stats    JobStats   `json:"stats"`
	Query    JSONLQuery `json:"query"`
	Matched  int        `json:"matched"`
	Returned int        `json:"returned"`
	Next     int        `json:"next,omitempty"`
}

type brief struct {
	// True only for observed overlap with another deleted NTFS file key.
	NTFSOverlap    bool            `json:"ntfs_shared_mapping,omitempty"`
	RepeatedBytes  int64           `json:"repeated_bytes,omitempty"`
	PrefixLimit    *PrefixLimit    `json:"prefix_limit,omitempty"`
	ReferenceScore *ReferenceScore `json:"reference_score,omitempty"`
	Event          string          `json:"event"`
	ID             string          `json:"candidate_id"`
	Driver         string          `json:"driver"`
	Offset         *int64          `json:"view_offset,omitempty"`
	Length         int64           `json:"length"`
	Readable       int64           `json:"readable"`
	Original       string          `json:"original"`
	StreamChecked  bool            `json:"stream_checked,omitempty"`
	StreamRecords  int             `json:"stream_records,omitempty"`
	ReportOnly     bool            `json:"nested_report_only,omitempty"`
	Coalesced      bool            `json:"coalesced,omitempty"`
	DeliveryState
}

// QueryJSONL writes one bounded snapshot page (default 64, maximum 256).
// Consume only on success with a final "end" record. End means page end,
// never job completion. The caller owns the writer and any buffering.
func QueryJSONL(ctx context.Context, w io.Writer, work, id string, q JSONLQuery) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w == nil || q.Limit < 0 || q.Limit > 256 || q.Offset < 0 || q.Driver != "" && !safefs.Name(q.Driver) || q.Grade != "" && !safefs.Name(q.Grade) || q.Snapshot != "" && !job.ValidID(q.Snapshot) {
		return ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 64
	}
	p, e := readStats(ctx, work, id)
	if e != nil {
		return e
	}
	if q.Snapshot != "" && p.stats.Snapshot != q.Snapshot {
		return ErrIdentity
	}
	return p.writePage(ctx, w, q)
}

func line(ctx context.Context, w io.Writer, v any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

func (p snapshot) writePage(ctx context.Context, w io.Writer, q JSONLQuery) error {
	// Early checkpoints may hold only the unfiltered validation prefix.
	if q.SelectedOnly {
		if p.plan == nil || !p.plan.Request.Selecting() || !p.stats.Finished {
			return fmt.Errorf("%w: selected-only requires a finished job with explicit candidate or object IDs", ErrGrant)
		}
		if !policy.BoundPlan(*p.plan, Grant{PlanID: p.stats.JobID}) {
			return ErrCorrupt
		}
	}
	// The header already carries the seal, so do not repeat the input pin.
	q.Snapshot = ""
	h := pageHeader{Event: "summary", Stats: p.stats, Query: q}
	rows := make([]brief, 0, q.Limit)
	for i := range p.report.Candidates {
		if e := ctx.Err(); e != nil {
			return e
		}
		x := &p.report.Candidates[i]
		if q.SelectedOnly {
			// Check every row before emitting the header, even when the
			// requested page is full or another filter hides this row.
			if x.SelectionExcluded == p.plan.Request.Selects(*x) {
				return ErrCorrupt
			}
			if x.SelectionExcluded {
				continue
			}
		}
		if q.Driver != "" && q.Driver != x.Driver || q.Grade != "" && q.Grade != x.Grade {
			continue
		}
		h.Matched++
		if h.Matched <= q.Offset || len(rows) >= q.Limit {
			continue
		}
		row := brief{NTFSOverlap: p.deleted.overlaps(i), PrefixLimit: x.PrefixLimit, ReferenceScore: x.ReferenceScore, Event: "candidate", ID: x.ID, Driver: x.Driver, Length: x.Region.Length, Readable: x.Readable, Original: originalResult(p.report.Summary, *x),
			ReportOnly: x.NestedReportOnly, Coalesced: x.Correlation != nil && x.Correlation.DeliverVia != "" && x.Correlation.DeliverVia != x.ID, DeliveryState: p.deliveries[i]}
		if x.AssumedZero > 0 {
			row.AssumedZero = x.AssumedZero
		}
		if x.File != nil {
			row.RepeatedBytes = x.File.RepeatedBytes
		} else {
			row.Offset = &x.Region.Offset
		}
		if x.Stream != nil {
			row.StreamChecked = true
			row.StreamRecords = len(x.Stream.Records)
		}
		rows = append(rows, row)
	}
	h.Returned = len(rows)
	if h.Returned > 0 && h.Matched > q.Offset+h.Returned {
		h.Next = q.Offset + h.Returned
	}
	if err := line(ctx, w, h); err != nil {
		return err
	}
	for i := range rows {
		if err := line(ctx, w, &rows[i]); err != nil {
			return err
		}
	}
	return line(ctx, w, struct {
		Event    string `json:"event"`
		JobID    string `json:"job_id"`
		Returned int    `json:"returned"`
	}{"end", p.stats.JobID, h.Returned})
}
