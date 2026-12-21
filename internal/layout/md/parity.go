package md

import (
	"context"
	"fmt"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func (a *array) parity(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	level, chunk := a.layout.Level, a.layout.Chunk
	count := len(a.slots)
	width := int64(count - (level - 4))
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		unit, inner := at/chunk, at%chunk
		position := unit / width
		layout, e := parityRow(level, a.layout.Layout, count, position)
		if e != nil {
			return e
		}
		target := layout.data[unit%width]
		base := position*chunk + inner
		length := min(w.End()-at, chunk-inner)
		refs := make([]request, count)
		for i := range refs {
			role := "data"
			switch i {
			case target:
				role = "target"
			case layout.p:
				role = "p"
			case layout.q:
				role = "q"
			}
			refs[i] = request{i, base, role}
		}
		e = a.aligned(ctx, at, length, refs, func(span c.Span, inputs []cell) error {
			return a.recoverStripe(ctx, span, layout, target, inputs, emit)
		})
		if e != nil {
			return e
		}
		at += length
	}
	return nil
}

func (a *array) recoverStripe(ctx context.Context, w c.Span, r row, target int, cells []cell, emit func(content.Piece) error) error {
	original := cells[target]
	direct := original.data != nil
	unavailable := func(reason string) error {
		return emit(content.Piece{Extent: c.Extent{Span: w, State: c.Missing, Reason: reason, Derivation: a.parityProof("parity-unavailable", cells, 0, w.Offset)}})
	}
	intact := func() error {
		return emit(content.Piece{Extent: c.Extent{Span: w, State: c.Data, SourceID: original.source.SourceID, Physical: original.source.Physical, Mapping: original.source.Mapping}, Bytes: original.data})
	}
	// Dirty or incompletely synchronized stripes cannot justify reconstructing
	// a missing data block from parity. Preserve the direct bytes separately.
	if !a.layout.Clean {
		if direct {
			return intact()
		}
		return unavailable("parity reconstruction disabled on unsynchronized array")
	}
	var absent []int
	for _, i := range r.data {
		if cells[i].data == nil {
			absent = append(absent, i)
		}
	}
	p := cells[r.p].data
	var q []byte
	if r.q >= 0 {
		q = cells[r.q].data
	}
	checks := 0
	if p != nil {
		checks++
	}
	if q != nil {
		checks++
	}
	if len(absent) > checks {
		if direct {
			return intact()
		}
		return unavailable("too many unavailable inputs in this stripe")
	}
	if direct && len(absent) == checks {
		return intact()
	}
	// Subtract known contributions from the available parity equations.
	// For a full row, any nonzero residue is an inconsistency. With a
	// single erasure and both parity inputs, two answers must agree.
	var rp, rq []byte
	if p != nil {
		rp = append([]byte(nil), p...)
	}
	if q != nil {
		rq = append([]byte(nil), q...)
	}
	for _, i := range r.data {
		if e := ctx.Err(); e != nil {
			return e
		}
		data := cells[i].data
		if data == nil {
			continue
		}
		if rp != nil {
			for j, b := range data {
				rp[j] ^= b
			}
		}
		if rq != nil {
			tab := &products[r.factors[i]]
			for j, b := range data {
				rq[j] ^= tab[b]
			}
		}
	}
	var result []byte
	var conflict []byte
	method := ""
	switch len(absent) {
	case 0:
		for _, residue := range [][]byte{rp, rq} {
			for j, b := range residue {
				if b != 0 {
					if conflict == nil {
						conflict = make([]byte, w.Length)
					}
					conflict[j] = 1
				}
			}
		}
	case 1:
		if rp != nil {
			result = rp
			method = "raid-p"
		}
		if rq != nil {
			divisor := r.factors[absent[0]]
			if divisor == 0 {
				return c.ErrCorrupt
			}
			tab := &products[reciprocals[divisor]]
			for j, b := range rq {
				rq[j] = tab[b]
			}
			if rp == nil {
				method = "raid-q"
				result = rq
			} else {
				method = "raid-pq-checked"
				for j, b := range rq {
					if b != rp[j] {
						if conflict == nil {
							conflict = make([]byte, w.Length)
						}
						conflict[j] = 1
					}
				}
			}
		}
	case 2:
		if direct || rp == nil || rq == nil {
			return c.ErrCorrupt
		}
		other := absent[0]
		if other == target {
			other = absent[1]
		}
		// P' = x + y and Q' = a*x + b*y within the RAID6 byte field.
		// Solve for the requested x, with the target's actual Q coefficient.
		b := r.factors[other]
		denom := r.factors[target] ^ b
		if denom == 0 {
			return c.ErrCorrupt
		}
		mult, divide := &products[b], &products[reciprocals[denom]]
		result = make([]byte, len(rp))
		for j, x := range rp {
			result[j] = divide[rq[j]^mult[x]]
		}
		method = "raid-pq"
	default:
		return c.ErrCorrupt
	}
	if direct && conflict == nil {
		return intact()
	}
	if !direct && len(result) != int(w.Length) {
		return fmt.Errorf("%w: incomplete parity solution", c.ErrCorrupt)
	}
	for start := int64(0); start < w.Length; {
		if e := ctx.Err(); e != nil {
			return e
		}
		end := w.Length
		if conflict != nil {
			end = start + 1
			for end < w.Length && conflict[start] == conflict[end] {
				end++
			}
		}
		item := content.Piece{Extent: c.Extent{Span: c.Span{Offset: w.Offset + start, Length: end - start}}}
		switch {
		case conflict != nil && conflict[start] != 0:
			item.State = c.Missing
			item.Reason = "inconsistent stripe parity"
			item.Derivation = a.parityProof("parity-conflict", cells, start, w.Offset+start)
		case direct:
			item.State = c.Data
			item.Mapping = content.ShiftMapping(original.source.Mapping, start)
			item.SourceID = original.source.SourceID
			item.Physical = original.source.Physical + start
			item.Bytes = original.data[start:end:end]
		default:
			item.State = c.Rebuilt
			item.Derivation = a.parityProof(method, cells, start, w.Offset+start)
			item.Bytes = result[start:end:end]
		}
		if e := emit(item); e != nil {
			return e
		}
		start = end
	}
	return nil
}
