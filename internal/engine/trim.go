package engine

import (
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/export"
)

// Add all derivative files after ordinary results and any raw block
// artifacts. Reconstruct each byte range from the source on every resume.
func (x *run) withTrim(parts []export.Part, receipts []c.Receipt, ordinary int) ([]export.Part, []c.Receipt, error) {
	st := x.state
	r := &st.Report
	if !st.ValidTrimState() || ordinary < 0 || ordinary > len(parts) || len(receipts) > len(parts) {
		return nil, nil, c.ErrCorrupt
	}
	if !st.Plan.Request.Trim {
		return parts, receipts, nil
	}
	if len(r.Trimmed) > 0 && len(receipts) != len(parts) {
		return nil, nil, c.ErrCorrupt
	}
	originalCount := len(parts)
	for i := 0; i < ordinary; i++ {
		if e := x.ctx.Err(); e != nil {
			return nil, nil, e
		}
		p := &parts[i]
		if p.AssumedZero != 0 || p.Logical.Length == 0 {
			continue
		}
		extra, digest, err := export.TrimCopy(x.ctx, *p)
		if err != nil {
			return nil, nil, err
		}
		p.Expected = digest
		if extra.Name != "" {
			parts = append(parts, extra)
		}
	}
	if !st.Plan.Request.ReportOnly {
		plan := make([]c.Receipt, 0, len(parts)-originalCount)
		for _, p := range parts[originalCount:] {
			plan = append(plan, c.Receipt{CandidateID: p.ID, File: p.Name, Logical: p.Logical, SHA256: p.Expected, Verified: true})
		}
		if err := st.BindTrim(plan); err != nil {
			return nil, nil, err
		}
	}
	if len(r.Trimmed) > len(parts)-originalCount {
		return nil, nil, c.ErrCorrupt
	}
	if len(r.Trimmed) > 0 {
		combined := make([]c.Receipt, 0, len(receipts)+len(r.Trimmed))
		combined = append(combined, receipts...)
		receipts = append(combined, r.Trimmed...)
	}
	var total, written int64
	for i, p := range parts {
		if p.Logical.Length < 0 || p.Logical.Length > math.MaxInt64-total {
			return nil, nil, c.ErrRange
		}
		total += p.Logical.Length
		if i < len(receipts) {
			written = total
		}
	}
	if written != r.Summary.Written {
		return nil, nil, c.ErrCorrupt
	}
	if cap := st.Plan.Request.Budget.WriteBytes; cap > 0 && total > cap {
		return nil, nil, c.ErrBudget
	}
	return parts, receipts, nil
}
