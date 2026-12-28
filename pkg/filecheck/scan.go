// Package filecheck validates formats on a single authorized logical view.
// It opens no paths, writes no files and makes no ownership or export decisions.
package filecheck

import (
	"context"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/validate"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type FileRule = c.FileRule
type RuleLength = c.RuleLength
type Record = c.StreamRecord
type Report = c.StreamReport

// Options requires explicit formats or rules. Zero limits select 256 MiB for
// each size and 4096 records. The marker allowance is four times MaxRecords.
type Options struct {
	Rules                 []FileRule
	Formats               []string
	MaxBytes, MaxExpanded int64
	MaxRecords            int
	HintBlockSize         int64 // requires translog-hint
	// TextBlockSize and TextMinScore require the text format.
	TextBlockSize int64
	TextMinScore  int
}

// observed rejects malformed readers. Unknown and inferred bytes interrupt
// signature and checksum continuity, including when they have placeholder data.
type observed struct {
	f.View
	desc f.Descriptor
}

func (v observed) Descriptor() f.Descriptor { return v.desc }

func (v observed) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	if !v.desc.Read.Contains(w) {
		return f.ErrRange
	}
	at := w.Offset
	gapEnd, gaps := int64(-1), 0
	e := v.View.Read(ctx, w, func(p f.Piece) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if at != p.Offset || !w.Contains(p.Span) {
			return f.ErrCorrupt
		}
		at = p.End()
		known, err := content.Observed(p)
		if err != nil {
			return err
		}
		if !known {
			p.Bytes = nil
			p.State = f.Missing
			if p.Offset != gapEnd {
				gaps++
				if gaps > 32768 {
					return f.ErrBudget
				}
			}
			gapEnd = p.End()
		}
		return emit(p)
	})
	if e != nil {
		return e
	}
	if at != w.End() {
		return f.ErrCorrupt
	}
	return ctx.Err()
}

// Scan checks the entire nonempty view. Supply fsdriver.Slice to constrain
// a wider input. Regions and gap offsets use the supplied view's coordinates.
// Read costs remain charged by that view. On error the result is empty.
func Scan(ctx context.Context, view f.View, opts Options) (Report, error) {
	if e := ctx.Err(); e != nil {
		return Report{}, e
	}
	if view == nil || len(opts.Formats) == 0 && len(opts.Rules) == 0 {
		return Report{}, f.ErrRange
	}
	ds, _, err := (driver.Registry{}).StreamDrivers(opts.Formats, opts.Rules)
	if err != nil {
		return Report{}, err
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = 256 << 20
	}
	if opts.MaxExpanded == 0 {
		opts.MaxExpanded = 256 << 20
	}
	if opts.MaxRecords == 0 {
		opts.MaxRecords = 4096
	}
	v := observed{view, view.Descriptor()}
	w := v.desc.Read
	if !w.Valid() || opts.MaxBytes < 1 || opts.MaxExpanded < 1 || opts.MaxRecords < 1 || opts.MaxRecords > 100000 {
		return Report{}, f.ErrRange
	}
	if w.Length > opts.MaxBytes {
		return Report{}, f.ErrBudget
	}
	q := c.Request{MaxRecord: max(int64(25), opts.MaxBytes), MaxExpanded: opts.MaxExpanded}
	for _, d := range ds {
		q.StreamFormats = append(q.StreamFormats, d.Name)
	}
	q.TextBlockSize, q.TextMinScore = opts.TextBlockSize, opts.TextMinScore
	q.HintBlockSize = opts.HintBlockSize
	if err = driver.CarveOptions(&q); err != nil {
		return Report{}, err
	}
	var m carve.Markers
	err = m.Extend(ctx, v, w, 4*opts.MaxRecords, q, ds...)
	if err != nil {
		return Report{}, err
	}
	losses, err := validate.IndexLosses(w, m.Gaps)
	if err != nil {
		return Report{}, err
	}
	out := Report{Range: w, Markers: m.Count(), Gaps: m.Gaps}
	pass := carve.NewEvaluator(v, q, ds, m)
	for i, n := 0, m.Headers(); i < n; i++ {
		name, start, results, e := pass.Check(ctx, i)
		if e != nil {
			return Report{}, e
		}
		if len(results) > opts.MaxRecords-len(out.Records) {
			return Report{}, f.ErrBudget
		}
		ambiguous := validate.Alternatives(results)
		for _, h := range results {
			r, e := h.Region(w, start, q.MaxRecord)
			if e != nil {
				return Report{}, e
			}
			readable := losses.Readable(r)
			item := Record{Driver: name, Region: r, Anchor: h.Anchor, Codec: h.Codec, Header: h.Header, Readable: readable,
				Result: h.Result, Grade: h.Grade(r.Length, readable, ambiguous), Reason: h.Reason}
			if !ambiguous && h.Bounded() {
				item.Revision = h.Revision
			}
			out.Records = append(out.Records, item)
		}
	}
	if e := ctx.Err(); e != nil {
		return Report{}, e
	}
	return out, nil
}
