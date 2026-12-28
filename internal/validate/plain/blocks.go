package plain

import (
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// Normalize binds defaults to the approved plan. A logical view can be
// shorter than Width, even when the caller limits it to a few bytes.
func Normalize(q *c.Request) error {
	if q.TextBlockSize == 0 {
		q.TextBlockSize = 4096
	}
	if q.TextMinScore == 0 {
		q.TextMinScore = 70
	}
	w := q.TextBlockSize
	if w < 512 || w > MaxBlock || w&(w-1) != 0 || q.TextMinScore < 1 || q.TextMinScore > 100 {
		return fmt.Errorf("%w: text block size or minimum score", c.ErrRange)
	}
	return nil
}

func Blocks(q c.Request) (validate.Grid, error) {
	if err := Normalize(&q); err != nil {
		return validate.Grid{}, err
	}
	width := q.TextBlockSize
	if q.MaxRecord < 1 {
		return validate.Grid{}, c.ErrRange
	}
	g := validate.Grid{Width: width, Limit: max(int64(1), q.MaxRecord/width) * width}
	score := q.TextMinScore
	g.Known = func(kind string) bool {
		if kind == "plain" {
			return score <= 40
		}
		for _, p := range profiles {
			if p.name == kind {
				return true
			}
		}
		return false
	}
	g.Classify = func(b []byte) string {
		r := Inspect(b)
		if r.Score < score {
			return ""
		}
		return r.Kind
	}
	maximum := q.MaxRecord
	g.Check = func(ctx context.Context, v content.View, w c.Span, kind string) ([]validate.Match, error) {
		if kind == "" || !g.ValidRun(v.Descriptor().Read, w, maximum) {
			return nil, c.ErrCorrupt
		}
		// Re-read each exact span. A checkpoint label never establishes
		// a candidate and a skipped block cannot be silently bridged.
		lowest := 100
		var padding, split, count int64
		next := w.Offset
		reader := g.Reader(w, func(block c.Span, b []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			r := Inspect(b)
			if block.Offset != next || r.Kind != kind || r.Score < score {
				return c.ErrCorrupt
			}
			next = block.End()
			lowest = min(lowest, r.Score)
			padding += int64(r.Padding)
			split += int64(r.Split)
			count++
			return nil
		})
		if err := v.Read(ctx, w, reader.Push); err != nil {
			return nil, err
		}
		if reader.Finish() != nil || next != w.End() {
			return nil, c.ErrCorrupt
		}
		reason := fmt.Sprintf("text %s, %d blocks of up to %d bytes, minimum score %d, retained %d trailing zero bytes and %d split UTF-8 bytes, original boundaries unknown", kind, count, width, lowest, padding, split)
		return []validate.Match{{End: w.End(), Codec: kind, Result: "prefix", Reason: reason}}, nil
	}
	return g, nil
}
