package carve

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// Keep budget exhaustion at the same read and timed checkpoint boundaries.
// Block classifiers can carry a run and its charge across batches. Leave
// them on the ordered reader, including in mixed searches.
func readParallelism(w c.Span, q c.Request, drivers []driver.Driver) int {
	if q.ScanShards < 2 || q.ScanWithHash || q.FromIndex != "" || q.Budget.ReadBytes != 0 || q.Budget.ScanSeconds != 0 {
		return 1
	}
	n := min(q.ScanShards, int(w.Length/(64<<10)))
	if q.ScanWorkers > 1 {
		n = min(n, q.ScanWorkers)
	}
	for _, d := range drivers {
		if d.Blocks != nil {
			return 1
		}
	}
	return max(n, 1)
}

type scanPart struct {
	owned   c.Span
	first   bool
	next    *scanPart
	ready   chan struct{}
	prefix  []content.Piece
	markers Markers
}

// Each worker scans its own starts, borrowing only the prefix of its right
// neighbor for verification. The final worker owns the batch's original
// lookahead. Publish copies after Read has released its resources. Never
// block a device callback on a different reader.
func (s *scanPart) read(ctx context.Context, v content.View, scan c.Span, halo int, emit func(content.Piece) error) error {
	if s == nil {
		return v.Read(ctx, scan, emit)
	}
	w := s.owned
	if s.next == nil {
		w = scan
	}
	cur := w.Offset
	err := v.Read(ctx, w, func(p content.Piece) error {
		if p.Offset != cur || !w.Contains(p.Span) {
			return c.ErrCorrupt
		}
		observed, err := content.Observed(p)
		if err != nil {
			return err
		}
		if !observed && len(p.Bytes) > 0 {
			return c.ErrCorrupt
		}
		cur = p.End()
		if n := int64(halo) - (p.Offset - w.Offset); !s.first && n > 0 {
			piece, err := p.Subspan(c.Span{Offset: p.Offset, Length: min(n, p.Length)})
			if err != nil {
				return err
			}
			piece.Bytes = slices.Clone(piece.Bytes)
			s.prefix = append(s.prefix, piece)
		}
		return emit(p)
	})
	if err != nil {
		return err
	}
	if cur != w.End() {
		return c.ErrCorrupt
	}
	close(s.ready)
	if cur < scan.End() {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-s.next.ready:
		}
		for _, p := range s.next.prefix {
			if p.Offset != cur || !scan.Contains(p.Span) {
				return c.ErrCorrupt
			}
			if err := emit(p); err != nil {
				return err
			}
			cur = p.End()
		}
		if cur != scan.End() {
			return c.ErrCorrupt
		}
	}
	return ctx.Err()
}

func readParts(ctx context.Context, v content.View, w c.Span, remaining, n int, q c.Request, selected []driver.Driver) (Markers, error) {
	if !v.Descriptor().Read.Contains(w) {
		return Markers{}, c.ErrRange
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var allowance atomic.Int64
	allowance.Store(int64(remaining))
	// A single allowance covers every part, including CPU workers on each one.
	q.ScanWorkers /= n
	parts := make([]scanPart, n)
	width, extra := w.Length/int64(n), w.Length%int64(n)
	cur := w.Offset
	for i := range parts {
		part := &parts[i]
		part.ready = make(chan struct{})
		part.first = i == 0
		part.owned = c.Span{Offset: cur, Length: width}
		if int64(i) < extra {
			part.owned.Length++
		}
		cur = part.owned.End()
		if i+1 < n {
			part.next = &parts[i+1]
		}
	}
	var wg sync.WaitGroup
	for i := range parts {
		wg.Go(func() {
			p := &parts[i]
			m, e := batch(ctx, v, p.owned, remaining, q, nil, p, &allowance, selected...)
			if e != nil {
				cancel(e)
				return
			}
			p.markers = m
		})
	}
	wg.Wait()
	var result Markers
	for i := range parts {
		for _, p := range parts[i].prefix {
			clear(p.Bytes)
		}
	}
	if e := context.Cause(ctx); e != nil {
		return Markers{}, e
	}
	for i := range parts {
		if e := result.Merge(parts[i].markers); e != nil {
			return Markers{}, e
		}
	}
	return result, nil
}
