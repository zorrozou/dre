package md

import (
	"bytes"
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func (a *array) mirror(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	requests := make([]request, len(a.slots))
	for i := range requests {
		requests[i] = request{i, w.Offset, "mirror"}
	}
	return a.replicas(ctx, w, requests, emit)
}

// Compare same-generation copies. Disagreement has no tie-breaker, even
// with a numerical majority. Isolate the exact disputed subranges.
func (a *array) replicas(ctx context.Context, w c.Span, requests []request, emit func(content.Piece) error) error {
	return a.aligned(ctx, w.Offset, w.Length, requests, func(logical c.Span, cells []cell) error {
		best := -1
		valid := 0
		var conflict []byte
		for i, c := range cells {
			if c.data == nil {
				continue
			}
			valid++
			if best == -1 {
				best = i
				continue
			}
			primary := cells[best].data
			if bytes.Equal(primary, c.data) {
				continue
			}
			if conflict == nil {
				conflict = make([]byte, len(primary))
			}
			for j, v := range c.data {
				if primary[j] != v {
					conflict[j] = 1
				}
			}
		}
		for at := int64(0); at < logical.Length; {
			if e := ctx.Err(); e != nil {
				return e
			}
			end := logical.Length
			if conflict != nil {
				end = at + 1
				for end < logical.Length && conflict[end] == conflict[at] {
					end++
				}
			}
			p := content.Piece{Extent: c.Extent{Span: c.Span{Offset: logical.Offset + at, Length: end - at}}}
			method := "mirror-agreement"
			switch {
			case best < 0:
				p.State = c.Missing
				p.Reason = "no readable current replica"
				method = "mirror-unavailable"
			case conflict != nil && conflict[at] != 0:
				p.State = c.Missing
				p.Reason = "current replicas disagree"
				method = "mirror-conflict"
			default:
				src := cells[best].source
				p.State = c.Data
				p.SourceID = src.SourceID
				p.Mapping = content.ShiftMapping(src.Mapping, at)
				p.Physical = src.Physical + at
				p.Bytes = cells[best].data[at:end:end]
				if valid < len(cells) {
					method = "mirror-fallback"
				}
			}
			p.Derivation = a.proof(method, cells, at)
			if e := emit(p); e != nil {
				return e
			}
			at = end
		}
		return nil
	})
}
