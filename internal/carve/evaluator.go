package carve

import (
	"context"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/validate"
)

// Evaluator is one sequential pass over the ordered markers of one view.
// Its private acceleration data belongs to that view and is never serialized.
type Evaluator struct {
	view     content.View
	request  c.Request
	drivers  []driver.Driver
	markers  Markers
	group    int
	prepared validate.Prepared
}

func NewEvaluator(v content.View, q c.Request, selected []driver.Driver, m Markers) *Evaluator {
	return &Evaluator{view: v, request: q, drivers: selected, markers: m, group: -1}
}

// Check accepts the next marker index, including a nonzero initial index
// from a durable checkpoint.
func (a *Evaluator) Check(ctx context.Context, i int) (string, int64, []validate.Match, error) {
	if e := ctx.Err(); e != nil {
		return "", 0, nil, e
	}
	group, start, e := a.markers.At(i)
	if e != nil || group >= len(a.drivers) {
		return "", 0, nil, c.ErrCorrupt
	}
	d, marks := a.drivers[group], a.markers.Groups[group]
	if d.Name != marks.Name {
		return "", 0, nil, c.ErrCorrupt
	}
	if d.Blocks != nil {
		grid, err := d.Blocks(a.request)
		if err != nil {
			return "", 0, nil, err
		}
		w, kind, err := marks.run(start)
		if err != nil || grid.Check == nil {
			return "", 0, nil, c.ErrCorrupt
		}
		matches, err := grid.Check(ctx, a.view, w, kind)
		return d.Name, start, matches, err
	}
	if len(marks.Runs) > 0 {
		return "", 0, nil, c.ErrCorrupt
	}
	q := a.request
	window, limited := d.Window(q)
	if limited {
		q.MaxRecord = window.Bytes
	}
	if a.group != group {
		var prepared validate.Prepared
		if d.Prepare != nil {
			at, found := slices.BinarySearch(marks.Headers, start)
			if !found {
				return "", 0, nil, c.ErrCorrupt
			}
			if d.PreviousHeaders {
				at = 0
			}
			prepared, e = d.Prepare(ctx, a.view, marks.Headers[at:], marks.Footers, q)
			if e != nil {
				return "", 0, nil, e
			}
		}
		if limited && window.Kind == "footer" {
			at, ok := slices.BinarySearch(marks.Headers, start)
			if !ok {
				return "", 0, nil, c.ErrCorrupt
			}
			prepared, e = indexWindow(ctx, a.view, d, marks.Headers[at:], marks.Footers, q, a.request.MaxRecord, prepared)
			if e != nil {
				return "", 0, nil, e
			}
		}
		a.group, a.prepared = group, prepared
	}
	var matches []validate.Match
	if a.prepared != nil {
		matches, e = a.prepared(ctx, start)
	} else {
		if d.UntilNext {
			// All groups are sorted independently. Use only the markers
			// explicitly selected in this plan, including those discovered
			// after a validation restart. No extra signatures or I/O.
			for _, g := range a.markers.Groups {
				at, _ := slices.BinarySearch(g.Headers, start+1)
				if at < len(g.Headers) {
					q.MaxRecord = min(q.MaxRecord, g.Headers[at]-start)
				}
			}
		}
		matches, e = d.Check(ctx, a.view, start, marks.Footers, q)
	}
	if e == nil && limited {
		e = checkWindow(d, marks, start, a.view.Descriptor().Read, a.request, window.Bytes, matches)
	}
	return d.Name, start, matches, e
}
