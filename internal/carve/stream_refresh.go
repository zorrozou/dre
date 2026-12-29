package carve

import (
	"context"
	"crypto/sha256"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// capture is a private window for signature matching only. It never
// supplies validation, provenance or output bytes. The logical descriptor
// retains the original grant, including the origin of displaced rules.
type capture struct {
	desc       c.ViewDescriptor
	start, end int64
	data       []byte
	gaps       []c.Span
}

func (v *capture) Descriptor() c.ViewDescriptor { return v.desc }

func (v *capture) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if !v.desc.Read.Contains(w) || w.Offset != v.start || w.End() > v.end {
		return c.ErrRange
	}
	// Only actual observed bytes are ever searchable. Splitting a run here
	// is immaterial; the matcher owns signatures across window boundaries.
	push := func(at, end int64, missing bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if at == end {
			return nil
		}
		p := content.Piece{Extent: c.Extent{Span: c.Span{Offset: at, Length: end - at}, State: c.Missing}}
		if !missing {
			p.State = c.Data
			n := end - v.start
			p.Bytes = v.data[at-v.start : n : n]
		}
		return emit(p)
	}
	at := w.Offset
	for _, g := range v.gaps {
		if g.Offset >= w.End() {
			break
		}
		if e := push(at, g.Offset, false); e != nil {
			return e
		}
		at = min(g.End(), w.End())
		if e := push(g.Offset, at, true); e != nil {
			return e
		}
	}
	return push(at, w.End(), false)
}

func (v *capture) advance(next int64) {
	n := v.end - next
	if n > 0 {
		copy(v.data[:n], v.data[next-v.start:v.end-v.start])
		v.gaps = gapSlice(v.gaps, c.Span{Offset: next, Length: n})
	} else {
		v.gaps = nil
	}
	v.start = next
}

// Stream consumes exactly one read of the grant. Feed the same pieces to
// both the region table and the ordinary source fingerprint before choosing
// whether to search. A failed pass cannot release any decision or marker.
func (r *Refresh) Stream(ctx context.Context, src content.View, b *RegionBuilder, q c.Request, ds []driver.Driver, observe func(content.Piece) error) (Markers, error) {
	var m Markers
	if r == nil || b == nil || src == nil || b.bound != r.bound || q.Read != r.bound || b.at != b.bound.Offset || src.Descriptor().Read != r.bound ||
		r.width > c.MaxStreamRegion || !q.ScanWithHash || !q.TrackBatches || q.ScanShards != 0 || len(ds) != len(r.old.Groups) || observe == nil {
		return m, c.ErrGrant
	}
	if err := ctx.Err(); err != nil {
		return m, err
	}
	clear(r.mask)
	pending := *r
	pending.mask = make([]byte, len(r.mask))
	end := r.bound.End()
	buf := make([]byte, min(r.bound.Length, r.width+maxLiteral-1))
	defer clear(buf)
	w := capture{desc: src.Descriptor(), start: r.bound.Offset, end: r.bound.Offset, data: buf}
	var limit error
	err := src.Read(ctx, r.bound, func(p content.Piece) error {
		if err := b.Add(p); err != nil {
			return err
		}
		if err := observe(p); err != nil {
			return err
		}
		if limit != nil {
			return nil
		}
		if p.Offset != w.end {
			return c.ErrCorrupt
		}
		// When the last region fits entirely inside the preceding lookahead,
		// finish both decisions on the very same callback.
		for w.end < p.End() || w.end == end && w.start < end {
			if e := ctx.Err(); e != nil {
				return e
			}
			n := min(r.width, end-w.start)
			own := c.Span{Offset: w.start, Length: n}
			stop := own.End() + min(int64(maxLiteral-1), end-own.End())
			hi := min(p.End(), stop)
			if hi > w.end {
				if len(p.Bytes) == 0 {
					w.gaps = AddGap(w.gaps, c.Span{Offset: w.end, Length: hi - w.end})
				} else {
					copy(buf[w.end-w.start:hi-w.start], p.Bytes[w.end-p.Offset:hi-p.Offset])
				}
				w.end = hi
			}
			if hi != stop {
				break
			}
			i := int((w.start - r.bound.Offset) / r.width)
			if len(b.sums) < (i+1)*sha256.Size {
				return c.ErrCorrupt
			}
			allowance := q.Budget.Candidates*4 - m.Count()
			var e error
			if pending.match(i, b.sums) {
				e = pending.Copy(&m, own, w.gaps, allowance, ds)
			} else {
				e = m.Extend(ctx, &w, own, allowance, q, ds...)
			}
			if MarkerLimit(e) {
				// Finish identity and loss checks, but retain no partial index.
				limit = e
				m = Markers{}
				return nil
			}
			if e != nil {
				return e
			}
			w.advance(own.End())
		}
		return nil
	})
	if err != nil {
		return Markers{}, err
	}
	if err := ctx.Err(); err != nil {
		return Markers{}, err
	}
	if b.at != end || limit == nil && w.start != end {
		return Markers{}, c.ErrCorrupt
	}
	if limit != nil {
		return Markers{}, limit
	}
	r.mask = pending.mask
	return m, nil
}
