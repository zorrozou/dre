package carve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type needle struct {
	pattern []byte
	width   int
	minimum int
	delta   int64
	accept  func([]byte) bool
	dst     *[]int64
}

func MarkerLimit(e error) bool { return errors.Is(e, markerLimit) }

var markerLimit = fmt.Errorf("%w: marker count", c.ErrBudget)

// Ownership follows the first literal byte, not the displaced candidate
// start. A split >=0 requests only true crossings of a read-piece boundary.
// The shorter probe is reserved for a real gap or the end of the grant.
func (nd needle) search(ctx context.Context, b []byte, base, origin, stop, split int64, partial bool, emit func(*[]int64, int64) error) error {
	width := nd.width
	if partial {
		width = nd.minimum
	}
	for len(b) >= width {
		if err := ctx.Err(); err != nil {
			return err
		}
		j := bytes.Index(b, nd.pattern)
		if j < 0 || j > len(b)-width {
			break
		}
		pos := base + int64(j)
		if pos >= stop || split >= 0 && pos >= split {
			break
		}
		if pos-origin >= nd.delta && (split < 0 || pos+int64(width) > split) && (nd.accept == nil || nd.accept(b[j:j+min(nd.width, len(b)-j)])) {
			if e := emit(nd.dst, pos-nd.delta); e != nil {
				return e
			}
		}
		b = b[j+1:]
		base = pos + 1
	}
	return nil
}

type markerBudget struct {
	local  *int
	shared *atomic.Int64
}

func (b markerBudget) save(dest *[]int64, at int64) error {
	if b.shared != nil {
		if b.shared.Add(-1) < 0 {
			return markerLimit
		}
	} else {
		if *b.local <= 0 {
			return markerLimit
		}
		*b.local--
	}
	*dest = append(*dest, at)
	return nil
}

type markerHit struct {
	dest *[]int64
	at   int64
}
type shard struct {
	hits []markerHit
	err  error
}

// searchPiece borrows one read-only piece until all workers have joined.
// One reader owns this piece. Each request may have several such readers.
// Each worker owns disjoint start positions; its lookahead is never charged
// or searched twice. Merge only successful work and in input order.
func searchPiece(ctx context.Context, p content.Piece, needles []needle, origin, stop int64, halo, workers int, budget markerBudget) error {
	n := len(p.Bytes)
	count := min(workers, n/(64<<10))
	if count < 2 || len(needles) == 0 {
		emit := budget.save
		for _, nd := range needles {
			if err := nd.search(ctx, p.Bytes, p.Offset, origin, stop, -1, false, emit); err != nil {
				return err
			}
		}
		return nil
	}
	left := budget.shared
	if left == nil {
		left = new(atomic.Int64)
		left.Store(int64(*budget.local))
	}
	results := make([]shard, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			start, end := n*i/count, n*(i+1)/count
			r := &results[i]
			emit := func(dst *[]int64, at int64) error {
				// One shared cap, even if all workers encounter dense input at once.
				if left.Add(-1) < 0 {
					return markerLimit
				}
				r.hits = append(r.hits, markerHit{dst, at})
				return nil
			}
			b := p.Bytes[start:min(n, end+halo)]
			limit := min(stop, p.Offset+int64(end))
			for _, nd := range needles {
				if err := nd.search(ctx, b, p.Offset+int64(start), origin, limit, -1, false, emit); err != nil {
					r.err = err
					return
				}
			}
		})
	}
	wg.Wait()
	if e := ctx.Err(); e != nil {
		return e
	}
	for _, r := range results {
		if r.err != nil {
			return r.err
		}
	}
	for _, r := range results {
		for _, h := range r.hits {
			*h.dest = append(*h.dest, h.at)
		}
	}
	if budget.shared == nil {
		*budget.local = int(left.Load())
	}
	return nil
}
