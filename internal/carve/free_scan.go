package carve

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// ExtendFree applies a completed, data-member-relative map to marker
// discovery. Gaps caused by missing source bytes remain distinct from
// positions omitted by policy. Search workers can still share one piece.
func (m *Markers) ExtendFree(ctx context.Context, v content.View, w c.Span, remaining int, q c.Request, x *u.FreeRanges, selected ...driver.Driver) error {
	if x == nil || v == nil || !q.ScanConfirmedFree || !q.FreeCarvesOnly || q.ScanShards != 0 || q.ScanWorkers < 0 || q.ScanWorkers > c.MaxScanWorkers {
		return c.ErrGrant
	}
	for _, d := range selected {
		if !d.SupportsFreeScan() {
			return c.ErrGrant
		}
	}
	next, e := batchWithRanges(ctx, v, w, remaining, q, m.Groups, nil, nil, x, selected...)
	if e != nil {
		return e
	}
	return m.Merge(next)
}

// The normal scanner owns literal starts in a batch, plus limited
// lookahead across its right boundary. Clip both to confirmed space.
// A discontinuity drops the seam, never concatenating opposite sides
// of an occupied byte, and never synthesizing a hole or a short probe.
func readFree(ctx context.Context, v content.View, scan c.Span, x *u.FreeRanges, reset func(), emit func(content.Piece) error) error {
	bound := v.Descriptor().Read
	if !bound.Contains(scan) || x.Stats().Span != (c.Span{Length: bound.Length}) {
		return c.ErrIdentity
	}
	area := c.Span{Offset: scan.Offset - bound.Offset, Length: scan.Length}
	// Walk and View.Read return only after their callbacks have finished.
	// Keep a single callback for the batch so the per-run state and
	// closure do not escape to a new allocation for every tiny interval.
	var w c.Span
	var next int64
	var failed error
	visit := func(p content.Piece) error {
		if failed != nil {
			return failed
		}
		if err := ctx.Err(); err != nil {
			failed = err
			return err
		}
		if p.Offset != next || !w.Contains(p.Span) || len(p.Bytes) > 0 && int64(len(p.Bytes)) != p.Length {
			failed = c.ErrCorrupt
			return failed
		}
		next = p.End()
		failed = emit(p)
		return failed
	}
	return x.Walk(ctx, area, func(r c.Span) error {
		reset()
		w = r
		w.Offset += bound.Offset
		next = w.Offset
		e := v.Read(ctx, w, visit)
		if failed != nil {
			return failed
		}
		if e != nil {
			return e
		}
		if next != w.End() {
			return c.ErrCorrupt
		}
		return ctx.Err()
	})
}
