// Package catalog separates content evidence from path and delivery authority.
package catalog

import (
	"context"
	"fmt"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// Build records file-relative offsets, preserving absolute source locations.
func Build(ctx context.Context, view content.View, q c.Request, format string, start int64, m validate.Match, alternative bool) (c.Candidate, error) {
	// A dynamic start must still fit the selected view and the record
	// allowance. Check before subtracting, including on resumed jobs.
	w := view.Descriptor().Read
	if start < w.Offset || start >= w.End() || m.Back < 0 || m.Back > start-w.Offset || m.End <= start || m.End > w.End() {
		return c.Candidate{}, c.ErrRange
	}
	start -= m.Back
	if m.Anchor < m.Back || m.Anchor >= m.End-start || q.MaxRecord > 0 && m.End-start > q.MaxRecord {
		return c.Candidate{}, c.ErrRange
	}
	signature := format + " signature at candidate start"
	if m.Anchor != 0 {
		signature = fmt.Sprintf("%s signature at candidate offset %d", format, m.Anchor)
	}
	bounded := m.Result == "passed" || m.Result == "structured"
	x := c.Candidate{
		Driver: format, ID: fmt.Sprintf("%s-%016x-%016x", format, start, m.End), ViewID: view.Descriptor().ID,
		Region: c.Span{Offset: start, Length: m.End - start}, Codec: m.Codec, Header: m.Header,
		Provenance: "unknown", Version: "unknown", Disposition: "withheld",
		Evidence: []c.Finding{{Check: "signature", Result: "passed", Reason: signature}, {Check: "boundary-check", Result: m.Result, Reason: m.Reason}},
	}
	if m.Revision > 0 && !alternative && bounded {
		x.Version = fmt.Sprintf("revision-%d", m.Revision)
	}
	compare := startComparison(q, q.Directory == "" && !alternative && bounded, start)
	err := view.Read(ctx, x.Region, func(p content.Piece) error {
		compare.add(p)
		e := p.Extent
		if e.State == c.Rebuilt && !content.Reconstructed(e) {
			return c.ErrCorrupt
		}
		e.Offset -= start
		x.Content = content.AppendExtent(x.Content, e)
		x.Readable += int64(len(p.Bytes))
		if len(x.Content) > 32768 {
			return c.ErrBudget
		}
		return nil
	})
	if err != nil {
		return c.Candidate{}, err
	}
	switch {
	case alternative:
		x.Grade = "ambiguous"
		x.Evidence = append(x.Evidence, c.Finding{Check: "boundary", Result: "unknown", Reason: "multiple possible endings"})
	case bounded && x.Readable == x.Region.Length:
		x.Grade = "verified"
		if m.Result == "structured" {
			x.Grade = "structured"
		}
		x.Disposition = "complete"
	case m.Result == "failed":
		x.Grade = "invalid"
	// A verified payload can coexist with a gap in a separate
	// unchecksummed range, for example an archive comment.
	case (m.Result == "unknown" || bounded) && x.Readable > 0 && x.Readable < x.Region.Length:
		x.Grade = "partial"
		if q.AllowPartial {
			x.Disposition = "fragments"
		}
	default:
		x.Grade = "unverified"
	}
	if q.Directory != "" {
		x.Disposition = "withheld"
		x.Evidence = append(x.Evidence, c.Finding{Check: "directory", Result: "unknown", Reason: "carved bytes lack directory attribution"})
	}
	compare.finish(q, &x)
	return x, nil
}
