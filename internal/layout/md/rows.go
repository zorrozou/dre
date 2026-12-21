package md

import (
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// request locates one parallel piece of a stripe or replica group.
type request struct {
	slot int
	pos  int64
	role string
}
type column struct {
	data  []byte
	parts []c.Extent
}
type cell struct {
	source c.Contribution
	data   []byte
}

// collect copies transient callback buffers and keeps missing spans separate.
// It never returns bytes for an unavailable contribution.
func (a *array) collect(ctx context.Context, r request, n int64) (column, error) {
	var col column
	if r.slot < 0 || r.slot >= len(a.slots) || r.pos < 0 || n <= 0 || n > 1<<20 {
		return col, c.ErrRange
	}
	m := a.slots[r.slot]
	if m.input == nil {
		col.parts = []c.Extent{{Span: c.Span{Length: n}, State: c.Missing, Reason: fmt.Sprintf("missing slot %d", r.slot)}}
		return col, nil
	}
	if r.pos > m.disk.Data.Length || n > m.disk.Data.Length-r.pos {
		return col, c.ErrRange
	}
	// A recovery offset is relative to the member's data area, not the
	// array volume. Never read bytes beyond this checkpoint as a replica.
	var suffix int64
	if m.disk.Role == "recovering" {
		suffix = n - min(n, max(0, m.disk.Recovered-r.pos))
		n -= suffix
		if n == 0 {
			col.parts = []c.Extent{{Span: c.Span{Length: suffix}, State: c.Missing, Reason: "outside synchronized prefix"}}
			return col, nil
		}
	}
	w := c.Span{Offset: m.disk.Data.Offset + r.pos, Length: n}
	col.data = make([]byte, n)
	next := w.Offset
	err := m.input.Read(ctx, w, func(p content.Piece) error {
		if p.Offset != next || !w.Contains(p.Span) || !content.ValidMapping(p.Mapping, p.Length) {
			return c.ErrCorrupt
		}
		next = p.End()
		p.Offset -= w.Offset
		// Nested parity needs an expandable dependency tree. Never discard
		// such provenance and label its result a direct current replica.
		if p.Derivation != nil {
			return fmt.Errorf("%w: nested redundancy", c.ErrGrant)
		}
		switch p.State {
		case c.Data:
			if int64(len(p.Bytes)) != p.Length || p.SourceID == "" || !(c.Span{Offset: p.Physical, Length: p.Length}).Valid() {
				return c.ErrCorrupt
			}
			copy(col.data[p.Offset:p.End()], p.Bytes)
		case c.Missing, c.Unreadable:
			if len(p.Bytes) != 0 {
				return c.ErrCorrupt
			}
		default:
			return fmt.Errorf("%w: unsupported member content state", c.ErrGrant)
		}
		col.parts = content.AppendExtent(col.parts, p.Extent)
		if len(col.parts) > 65536 {
			return c.ErrBudget
		}
		return nil
	})
	if err != nil {
		return col, err
	}
	if next != w.End() {
		return col, c.ErrCorrupt
	}
	if suffix != 0 {
		col.parts = append(col.parts, c.Extent{Span: c.Span{Offset: n, Length: suffix}, State: c.Missing, Reason: "outside synchronized prefix"})
	}
	return col, nil
}

// aligned takes the union of all member boundaries. Every callback region
// has one availability state and one provenance reference per member.
func (a *array) aligned(ctx context.Context, logical int64, n int64, requests []request, apply func(c.Span, []cell) error) error {
	if len(requests) == 0 || len(requests) > maxSlots || !(c.Span{Offset: logical, Length: n}).Valid() {
		return c.ErrRange
	}
	step := min(int64(1<<20), int64(16<<20)/int64(len(requests)))
	for offset := int64(0); offset < n; {
		length := min(n-offset, step)
		columns := make([]column, len(requests))
		for i, r := range requests {
			if e := ctx.Err(); e != nil {
				return e
			}
			r.pos += offset
			col, e := a.collect(ctx, r, length)
			if e != nil {
				return e
			}
			columns[i] = col
		}
		cells := make([]cell, len(requests))
		for at := int64(0); at < length; {
			if e := ctx.Err(); e != nil {
				return e
			}
			end := length
			for _, col := range columns {
				if len(col.parts) == 0 || col.parts[0].Offset > at || col.parts[0].End() <= at {
					return c.ErrCorrupt
				}
				end = min(end, col.parts[0].End())
			}
			for i, col := range columns {
				piece := col.parts[0]
				source := c.Contribution{Mapping: content.ShiftMapping(piece.Mapping, at-piece.Offset), Role: requests[i].role, Slot: requests[i].slot, State: piece.State, SourceID: piece.SourceID, Physical: piece.Physical, Reason: piece.Reason}
				if source.SourceID != "" {
					source.Physical += at - piece.Offset
				}
				if content.Tracing(ctx) {
					step := &c.Mapping{View: a.desc.ID, Kind: "md-" + source.Role, Logical: logical + offset + at, Next: source.Mapping}
					if member := a.slots[source.Slot]; member.input != nil {
						step.Parent = member.input.Descriptor().ID
						step.Address = member.disk.Data.Offset + requests[i].pos + offset + at
					}
					source.Mapping = step
				}
				cells[i] = cell{source: source}
				if piece.State == c.Data {
					cells[i].data = col.data[at:end:end]
				}
				if piece.End() == end {
					columns[i].parts = col.parts[1:]
				}
			}
			if e := apply(c.Span{Offset: logical + offset + at, Length: end - at}, cells); e != nil {
				return e
			}
			at = end
		}
		offset += length
	}
	return nil
}
func (a *array) proof(method string, cells []cell, offset int64) *c.Derivation {
	d := &c.Derivation{View: a.desc.ID, Method: method, Inputs: make([]c.Contribution, len(cells))}
	for i, v := range cells {
		d.Inputs[i] = v.source
		d.Inputs[i].Mapping = content.ShiftMapping(v.source.Mapping, offset)
		if d.Inputs[i].SourceID != "" {
			d.Inputs[i].Physical += offset
		}
	}
	return d
}

func (a *array) parityProof(method string, cells []cell, delta, logical int64) *c.Derivation {
	proof := a.proof(method, cells, delta)
	width := len(a.slots) - (a.layout.Level - 4)
	proof.Stripe = &c.StripePosition{Logical: logical, Number: logical / a.layout.Chunk / int64(width), Columns: width, Chunk: a.layout.Chunk}
	return proof
}
