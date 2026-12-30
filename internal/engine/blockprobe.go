package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"slices"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func incompleteProbe(reason string) *c.BlockDecision {
	return &c.BlockDecision{Selection: "incomplete", Reason: reason}
}

// Drivers provide observations, never the decision. Reconcile position,
// full-page coverage, counts and sample roots before accepting a report.
func classifyBlocks(ctx context.Context, options f.BlockOptions, size int64, rows []c.BlockEvidence, complete bool) (*c.BlockDecision, error) {
	if len(rows) != len(options.Sizes) || len(rows) == 0 || size <= 0 {
		return nil, c.ErrCorrupt
	}
	decision := &c.BlockDecision{}
	available := options.MaxCandidates
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := options.Sizes[i]
		if b <= 0 || row.BlockSize != b || row.ReadablePages < 0 || row.MissingPages < 0 || row.ReadablePages > size/b || row.MissingPages != size/b-row.ReadablePages ||
			row.TrailingBytes != size%b || row.Markers < 0 || row.Markers > row.ReadablePages ||
			row.Pages < 0 || int64(row.Pages) > row.Markers || row.Roots < 0 || row.Roots > row.Pages || row.Rejected < 0 || row.Rejected > row.Roots ||
			row.CheckedRoots < 0 || row.CheckedRoots > row.Roots-row.Rejected || row.Hits < 0 || (row.Hits == 0) != (row.CheckedRoots == 0) ||
			row.MultipleEnds < 0 || row.MultipleEnds > row.CheckedRoots || row.Limited < 0 || row.Limited > row.Roots || row.Unavailable < 0 || row.Unavailable > row.Roots ||
			row.CheckedBytes < 0 || row.Hits > 0 && row.CheckedBytes == 0 || row.Basis == "" || !f.ValidText(row.Basis, 1024) || len(row.Examples) != min(8, row.CheckedRoots) {
			return nil, c.ErrCorrupt
		}
		if !validFormatCounts(options.Formats, row) {
			return nil, c.ErrCorrupt
		}
		if row.Hits > available {
			return nil, c.ErrBudget
		}
		available -= row.Hits
		previous := int64(-1)
		for _, example := range row.Examples {
			if example.Offset <= previous || example.Offset%b != 0 || example.Offset > size-b || !job.ValidID(example.PageSHA256) {
				return nil, c.ErrCorrupt
			}
			previous = example.Offset
		}
		if row.Hits > 0 {
			decision.Matching = append(decision.Matching, b)
		}
		if size < b || row.MissingPages > 0 || row.Limited > 0 || row.Unavailable > 0 {
			complete = false
		}
	}
	switch {
	case !complete:
		decision.Selection = "incomplete"
		decision.Reason = "missing ranges, uncertain partition or record limits prevent a complete comparison"
	case len(decision.Matching) == 0:
		decision.Selection = "no_match"
		decision.Reason = "no requested size yielded the required evidence"
	case len(decision.Matching) == 1:
		decision.Selection = "unique_in_requested_set"
		decision.Selected = decision.Matching[0]
		decision.Reason = "one requested size yielded the required evidence, historical identity remains unknown"
	default:
		decision.Selection = "ambiguous"
		decision.Reason = "several requested sizes yielded the required evidence"
	}
	return decision, nil
}

// Check the sampled page identities in the authorized member again.
// This validates report coordinates, not the driver's format-specific proof.
func verifyBlockExamples(ctx context.Context, v f.Volume, rows []c.BlockEvidence) error {
	m, err := v.Single()
	if err != nil {
		return err
	}
	for _, row := range rows {
		for _, example := range row.Examples {
			b, ok, err := f.Exact(ctx, m.View, example.Offset, row.BlockSize)
			if err != nil {
				return err
			}
			if !ok {
				return c.ErrIdentity
			}
			h := sha256.Sum256(b)
			if hex.EncodeToString(h[:]) != example.PageSHA256 {
				return c.ErrIdentity
			}
		}
	}
	return ctx.Err()
}

func (x *run) probeBlocks() error {
	st := x.state
	q, r := st.Plan.Request, &st.Report
	s := &r.Summary
	if st.Phase != "scan" && st.Phase != "done" || r.MD != nil || r.LVM != nil || r.Allocation != nil || len(r.Candidates) != 0 || len(r.Receipts) != 0 ||
		len(r.Filesystems) != 0 || len(r.Volumes) != 0 || s.Written != 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" {
		return c.ErrCorrupt
	}
	decision := incompleteProbe("the requested partition could not be resolved")
	var rows []c.BlockEvidence
	if !layoutReportOnly(st) {
		formats, systems, e := x.registry.Resolve(q.Drivers)
		if e != nil {
			return e
		}
		if len(formats) != 0 || len(systems) != 1 {
			return c.ErrCorrupt
		}
		driver, ok := systems[0].Driver.(f.BlockProber)
		if !ok {
			return c.ErrIdentity
		}
		v, e := catalog.Volume(x.view)
		if e != nil {
			return e
		}
		opts := f.BlockOptions{Sizes: slices.Clone(q.ProbeBlockSizes), MaxCandidates: q.Budget.Candidates, MaxRecord: q.MaxRecord}
		if len(q.ProbeBlockFormats) > 0 {
			if _, ok := driver.(f.BlockFormatProber); !ok {
				return c.ErrIdentity
			}
			opts.Formats = slices.Clone(q.ProbeBlockFormats)
			opts.MaxExpanded = q.MaxExpanded
		}
		rows, e = driver.ProbeBlocks(x.ctx, v, opts)
		if e != nil {
			return e
		}
		opts.Sizes = q.ProbeBlockSizes
		opts.Formats = q.ProbeBlockFormats
		complete := len(x.losses) == 0 && (r.Layout == nil || r.Layout.Status == "consistent")
		decision, e = classifyBlocks(x.ctx, opts, x.view.Descriptor().Read.Length, rows, complete)
		if e != nil {
			return e
		}
		if e = verifyBlockExamples(x.ctx, v, rows); e != nil {
			return e
		}
		rows = slices.Clone(rows)
		for i := range rows {
			rows[i].Examples = slices.Clone(rows[i].Examples)
			rows[i].Formats = slices.Clone(rows[i].Formats)
		}
	}
	if e := x.ctx.Err(); e != nil {
		return e
	}
	if e := x.file.Check(); e != nil {
		return e
	}
	if st.Phase == "done" && (!reflect.DeepEqual(s.BlockProbe, decision) || !reflect.DeepEqual(r.BlockSizes, rows)) {
		return c.ErrIdentity
	}
	// Only the final durable checkpoint may carry a selected size.
	if e := x.event("block-survey"); e != nil {
		return e
	}
	if e := x.ctx.Err(); e != nil {
		return e
	}
	if e := x.file.Check(); e != nil {
		return e
	}
	s.BlockProbe = decision
	r.BlockSizes = rows
	s.Status = "completed"
	if decision.Selection == "incomplete" {
		s.Status = "partial"
	}
	st.Phase = "done"
	return x.save("done")
}

// Count one format for each matched root, even when several roots
// describe a single mapping. Do not let samples overstate any count.
func validFormatCounts(requested []string, row c.BlockEvidence) bool {
	if len(row.Formats) != len(requested) || len(requested) > 16 {
		return false
	}
	if len(requested) == 0 {
		for _, p := range row.Examples {
			if p.Format != "" {
				return false
			}
		}
		return true
	}
	roots, hits := row.CheckedRoots, row.Hits
	for i, x := range row.Formats {
		if x.Format == "" || x.Format != requested[i] || i > 0 && x.Format <= requested[i-1] ||
			x.CheckedRoots < 0 || x.CheckedRoots > roots || x.Hits < 0 || x.Hits > hits ||
			(x.CheckedRoots == 0) != (x.Hits == 0) {
			return false
		}
		roots -= x.CheckedRoots
		hits -= x.Hits
	}
	if roots != 0 || hits != 0 {
		return false
	}
	var observed [16]int
	for _, p := range row.Examples {
		i, ok := slices.BinarySearch(requested, p.Format)
		if !ok {
			return false
		}
		observed[i]++
		if observed[i] > row.Formats[i].CheckedRoots {
			return false
		}
	}
	return true
}
