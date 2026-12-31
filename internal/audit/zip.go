package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/pkg/filecheck"
)

// ZIPOptions selects one complete receipt. Both limits are mandatory.
// IncludeData requests verified content explicitly, never an archive path.
type ZIPOptions struct {
	Snapshot    string `json:"snapshot"`
	CandidateID string `json:"candidate_id"`
	MaxRecord   int64  `json:"max_record"`
	MaxExpanded int64  `json:"max_expanded"`
	IncludeData bool   `json:"include_data,omitempty"`
}

// ZIPResult keeps receipt and content hashes distinct. The second hash
// describes bytes derived from the first, not another recovery receipt.
type ZIPResult struct {
	JobID          string `json:"job_id"`
	Snapshot       string `json:"snapshot"`
	CandidateID    string `json:"candidate_id"`
	RecordBytes    int64  `json:"record_bytes"`
	RecordSHA256   string `json:"record_sha256"`
	ExpandedBytes  int64  `json:"expanded_bytes"`
	ExpandedSHA256 string `json:"expanded_sha256"`
	Data           []byte `json:"data_base64,omitempty"`
}

type zipSelection struct {
	id   string
	raw  []byte
	hash string
}

func (z *zipSelection) buffer() []byte { return z.raw }

// Before admitting any payload bytes, require the ordinary export actually
// produced by a complete ZIP-entry candidate. A verified receipt alone may
// still describe a different format, a fragment or a size-limited copy.
func (z *zipSelection) prepare(ctx context.Context, r *c.Report, limit int64) (int, error) {
	var found *c.Candidate
	for i := range r.Candidates {
		if e := ctx.Err(); e != nil {
			return 0, e
		}
		x := &r.Candidates[i]
		if x.ID != z.id {
			continue
		}
		if found != nil {
			return 0, c.ErrCorrupt
		}
		found = x
	}
	x := found
	if x == nil || x.Driver != "zip-entry" || x.Codec != x.Driver || x.Grade != "verified" || !x.CarvedWhole() || x.Disposition != "complete" || x.AssumedZero != 0 || x.SelectionExcluded || x.NestedReportOnly {
		return 0, c.ErrGrant
	}
	index := -1
	for i, rec := range r.Receipts {
		if e := ctx.Err(); e != nil {
			return 0, e
		}
		if rec.CandidateID != z.id {
			continue
		}
		if index >= 0 || !rec.Verified || rec.AssumedZero != 0 || rec.LimitedFrom != 0 || rec.Logical != (c.Span{Length: x.Region.Length}) || rec.File != z.id+".bin" || x.CheckedSHA256 != "" && x.CheckedSHA256 != rec.SHA256 {
			return 0, c.ErrCorrupt
		}
		index = i
		z.hash = rec.SHA256
	}
	if index < 0 {
		return 0, c.ErrGrant
	}
	if x.Region.Length > limit {
		return 0, c.ErrBudget
	}
	z.raw = make([]byte, x.Region.Length)
	return index, nil
}

// ZIPContent uses the same read and final identity checks as Verify. The
// verified in-memory copy is the one passed to the decoder. No second open.
func ZIPContent(ctx context.Context, p c.PlanSpec, g c.Grant, opt ZIPOptions) (ZIPResult, error) {
	var empty ZIPResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if opt.MaxRecord <= 0 || opt.MaxExpanded <= 0 || opt.MaxRecord > filecheck.MaxZIPEntryBytes || opt.MaxExpanded > filecheck.MaxZIPEntryBytes {
		return empty, c.ErrRange
	}
	q := p.Request
	if !safefs.Name(opt.CandidateID) || !slices.Contains(q.Drivers, "zip-entry") || q.MaxExpanded <= 0 || q.MaxRecord <= 0 {
		return empty, c.ErrGrant
	}
	target := zipSelection{id: opt.CandidateID}
	check, err := review(ctx, p, g, Options{Snapshot: opt.Snapshot, Limit: 1, MaxBytes: min(q.MaxRecord, opt.MaxRecord), Details: true}, &target)
	if err != nil {
		return empty, err
	}
	if check.Checked != 1 || check.Matched != 1 || len(check.Items) != 1 || check.Items[0].Kind != "ordinary" || check.Items[0].CandidateID != target.id || check.ReadBytes != int64(len(target.raw)) {
		return empty, c.ErrIdentity
	}
	data, err := filecheck.DecodeZIPEntry(ctx, target.raw, min(q.MaxExpanded, opt.MaxExpanded))
	if err != nil {
		return empty, err
	}
	h := sha256.Sum256(data)
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	result := ZIPResult{JobID: p.ID, Snapshot: opt.Snapshot, CandidateID: target.id, RecordBytes: check.ReadBytes, RecordSHA256: target.hash, ExpandedBytes: int64(len(data)), ExpandedSHA256: hex.EncodeToString(h[:])}
	if opt.IncludeData {
		result.Data = data
	}
	return result, nil
}
