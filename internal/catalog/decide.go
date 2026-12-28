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
	region, err := m.Region(view.Descriptor().Read, start, q.MaxRecord)
	if err != nil {
		return c.Candidate{}, err
	}
	start = region.Offset
	signature := format + " signature at candidate start"
	if m.Anchor != 0 {
		signature = fmt.Sprintf("%s signature at candidate offset %d", format, m.Anchor)
	}
	bounded := m.Bounded()
	x := c.Candidate{
		Driver: format, ID: fmt.Sprintf("%s-%016x-%016x", format, start, m.End), ViewID: view.Descriptor().ID,
		Region: region, Codec: m.Codec, Header: m.Header,
		Provenance: "unknown", Version: "unknown", Disposition: "withheld",
		Evidence: []c.Finding{{Check: "signature", Result: "passed", Reason: signature}, {Check: "boundary-check", Result: m.Result, Reason: m.Reason}},
	}
	if format == "text" {
		x.Evidence[0] = c.Finding{Check: "text-heuristic", Result: "passed", Reason: "readable blocks met the selected text score threshold"}
	}
	if m.Revision > 0 && !alternative && bounded {
		x.Version = fmt.Sprintf("revision-%d", m.Revision)
	}
	profile := q.CarveFilter != nil && q.CarveFilter.MinConfidence != nil
	var prefix firstBytes
	compare := startComparison(q, q.CarveFilter.PrefixFor(region.Length) == 0 && q.Directory == "" && !alternative && bounded, start)
	err = view.Read(ctx, x.Region, func(p content.Piece) error {
		compare.add(p)
		if profile {
			prefix.add(p.Offset-start, p.Bytes)
		}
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
	if profile {
		x.ReferenceScore = prefix.reference(&x)
	}
	x.Grade = m.Grade(x.Region.Length, x.Readable, alternative)
	if e := prefixLimit(q.CarveFilter, &x); e != nil {
		return c.Candidate{}, e
	}
	switch x.Grade {
	case "ambiguous":
		x.Evidence = append(x.Evidence, c.Finding{Check: "boundary", Result: "unknown", Reason: "multiple possible endings"})
	case "verified", "structured":
		x.Disposition = "complete"
	case "partial":
		if q.AllowPartial && (x.PrefixLimit == nil || x.PrefixLimit.Eligible > 0) {
			x.Disposition = "fragments"
		}
	}
	if q.Directory != "" {
		x.Disposition = "withheld"
		x.Evidence = append(x.Evidence, c.Finding{Check: "directory", Result: "unknown", Reason: "carved bytes lack directory attribution"})
	}
	compare.finish(q, &x)
	return x, nil
}
