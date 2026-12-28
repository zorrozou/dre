package validate

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Grid is for headerless, block-oriented formats. The origin is the first
// approved byte of this view. A run never straddles a Limit-sized partition.
// This makes the split deterministic across batch sizes and restarts.
type Grid struct {
	Width, Limit int64
	Known        func(string) bool
	Classify     func([]byte) string
	Check        func(context.Context, content.View, c.Span, string) ([]Match, error)
}

func (g Grid) Aligned(bound, w c.Span) bool {
	return bound.Contains(w) && g.Width >= 512 && g.Width <= 65536 && g.Width&(g.Width-1) == 0 &&
		g.Limit >= g.Width && g.Limit%g.Width == 0 &&
		(w.Offset-bound.Offset)%g.Width == 0 &&
		(w.End() == bound.End() || (w.End()-bound.Offset)%g.Width == 0)
}

func (g Grid) ValidRun(bound, w c.Span, maximum int64) bool {
	return g.Aligned(bound, w) && w.Length <= maximum &&
		w.Length <= g.Limit-(w.Offset-bound.Offset)%g.Limit
}

// Blocks keeps at most one block of borrowed input. A gap discards the
// entire touched block, including a short final block. A long gap must
// not require one callback or iteration for every missing block.
type Blocks struct {
	area             c.Span
	width, at, start int64
	buf              []byte
	emit             func(c.Span, []byte) error
}

func (g Grid) Reader(w c.Span, emit func(c.Span, []byte) error) *Blocks {
	return &Blocks{area: w, width: g.Width, at: w.Offset, start: w.Offset, buf: make([]byte, g.Width), emit: emit}
}

func (r *Blocks) Push(p content.Piece) error {
	end := r.area.End()
	// A signature driver may request lookahead beyond this batch.
	if r.at == end {
		return nil
	}
	if p.Offset != r.at {
		return c.ErrCorrupt
	}
	seen, err := content.Observed(p)
	if err != nil {
		return err
	}
	last := min(end, p.End())
	if !seen {
		r.at = last
		r.start = last
		if rem := (last - r.area.Offset) % r.width; rem != 0 {
			r.start += min(r.width-rem, end-last)
		}
		return nil
	}
	r.at = max(r.at, min(last, r.start))
	for r.at < last {
		stop := r.start + min(r.width, end-r.start)
		n := min(stop, last) - r.at
		copy(r.buf[r.at-r.start:], p.Bytes[r.at-p.Offset:r.at-p.Offset+n])
		r.at += n
		if r.at == stop {
			w := c.Span{Offset: r.start, Length: stop - r.start}
			if err := r.emit(w, r.buf[:w.Length]); err != nil {
				return err
			}
			r.start = stop
		}
	}
	return nil
}

func (r *Blocks) Finish() error {
	if r.at != r.area.End() || r.start != r.at {
		return c.ErrCorrupt
	}
	return nil
}
