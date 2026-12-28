package engine

import (
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/export"
)

// Recreate the map and all expected hashes from the authorized view on
// resume. An old report is never a set of instructions to read from disk.
func (x *run) bindRaw(resume bool) error {
	st := x.state
	q := st.Plan.Request
	r := &st.Report
	if x.raw == nil {
		if r.RawFragments != nil || r.Summary.RawFiles != 0 || r.Summary.RawWritten != 0 || q.RawBlockSize != 0 && !layoutReportOnly(st) {
			return c.ErrCorrupt
		}
		return nil
	}
	s := x.raw.Summary()
	if q.RawBlockSize != s.BlockSize || s.Region != x.view.Descriptor().Read {
		return c.ErrCorrupt
	}
	if resume {
		if r.RawFragments == nil || r.RawFragments.RawSummary != s || len(r.RawFragments.Receipts) != r.Summary.RawFiles {
			return c.ErrIdentity
		}
	} else {
		r.RawFragments = &c.RawReport{RawSummary: s}
	}
	if len(q.Drivers) == 0 {
		if len(r.Candidates) != 0 || len(r.Receipts) != 0 || st.Checked != 0 || len(st.Markers.Groups) != 0 {
			return c.ErrCorrupt
		}
		st.Cursor = s.Region.End()
	}
	return nil
}

// Block artifacts have their own receipts, but use the same staging,
// exclusive publication, read-back and restart path as object delivery.
func (x *run) withRaw(parts []export.Part) ([]export.Part, []c.Receipt, error) {
	st := x.state
	r := &st.Report
	if x.raw == nil {
		return parts, r.Receipts, nil
	}
	a := r.RawFragments
	if len(r.Receipts) > len(parts) || len(a.Receipts) > 0 && len(r.Receipts) != len(parts) {
		return nil, nil, c.ErrCorrupt
	}
	receipts := make([]c.Receipt, 0, len(r.Receipts)+len(a.Receipts))
	receipts = append(receipts, r.Receipts...)
	receipts = append(receipts, a.Receipts...)
	for _, artifact := range x.raw.Artifacts() {
		w := c.Span{Length: artifact.Length}
		parts = append(parts, export.Part{ID: artifact.ID, Name: artifact.Name, Expected: artifact.Expected, View: artifact.View, Source: w, Logical: w})
	}
	if len(receipts) > len(parts) {
		return nil, nil, c.ErrCorrupt
	}
	var total, written, packed int64
	for i, v := range parts {
		if v.Logical.Length < 0 || v.Logical.Length > math.MaxInt64-total {
			return nil, nil, c.ErrRange
		}
		total += v.Logical.Length
		if i < len(receipts) {
			written = total
			if i >= len(r.Receipts) {
				packed += v.Logical.Length
			}
		}
	}
	if written != r.Summary.Written-r.Summary.TrimWritten || packed != r.Summary.RawWritten {
		return nil, nil, c.ErrCorrupt
	}
	// Do not start a combined delivery when the indices or map would
	// exceed the grant after publishing the data.
	if limit := st.Plan.Request.Budget.WriteBytes; limit > 0 && total > limit {
		return nil, nil, c.ErrBudget
	}
	return parts, receipts, nil
}
