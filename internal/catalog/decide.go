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
	x := c.Candidate{
		Driver: format, ID: fmt.Sprintf("%s-%016x-%016x", format, start, m.End), ViewID: view.Descriptor().ID,
		Region: c.Span{Offset: start, Length: m.End - start}, Codec: m.Codec,
		Provenance: "unknown", Version: "unknown", Disposition: "withheld",
		Evidence: []c.Finding{{Check: "signature", Result: "passed", Reason: format + " signature at candidate start"}, {Check: "boundary-check", Result: m.Result, Reason: m.Reason}},
	}
	compare := startComparison(q, q.Directory == "" && !alternative && m.Result == "passed", start)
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
	case m.Result == "passed" && x.Readable == x.Region.Length:
		x.Grade = "verified"
		x.Disposition = "complete"
	case m.Result == "failed":
		x.Grade = "invalid"
	case m.Result == "unknown" && x.Readable > 0 && x.Readable < x.Region.Length:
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
