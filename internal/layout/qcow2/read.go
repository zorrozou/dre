package qcow2

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	h "github.com/zorrozou/dre/pkg/history"
)

type spanLookup = h.Local[int64, uint64]

func (v *image) name(ref h.Revision) string {
	if ref == v.tip {
		return v.d.ID
	}
	return v.d.ID + "/" + ref.ID
}

// A lookup is in guest bytes. Different cluster sizes can occur in the
// same chain. Split at every consulted boundary, including a shorter
// backing image's end. No parent is queried for an explicit zero cluster.
func (v *image) piece(ctx context.Context, at, limit int64, emit func(content.Piece) error) (int64, error) {
	var path []c.Mapping
	var reader content.View
	var state c.State
	var why string
	read := func(ctx context.Context, ref h.Revision, key int64) (spanLookup, error) {
		t := v.layers[ref]
		if t == nil {
			return spanLookup{}, c.ErrCorrupt
		}
		m := c.Mapping{View: v.name(ref), Logical: key, Table: ref.ID}
		result := spanLookup{Ref: ref, Record: h.Record[int64, uint64]{Key: key, State: h.Present}}
		if key >= t.size {
			m.Kind = "qcow2-past-parent"
			m.CurrentOnly = true
			state, why = c.Zero, "outside known backing length"
		} else if t.cluster == 0 {
			limit = min(limit, t.size)
			m.Kind = "qcow2-raw"
			m.Parent = ref.ID
			m.Address = key
			reader = t.host
		} else {
			block, delta := key/t.cluster, key%t.cluster
			limit = min(limit, t.size, key+min(limit-key, t.cluster-delta))
			count := t.cluster / 8
			m.Record = t.l1 + 8*(block/count)
			if ptr := t.l2[block/count]; ptr != 0 {
				m.Record = ptr + 8*(block%count)
			}
			raw := t.blocks[block]
			result.Record.Value = raw
			switch {
			case raw&1 != 0:
				m.Kind = "qcow2-zero"
				m.CurrentOnly = true
				state, why = c.Zero, "QCOW2 explicit zero cluster"
			case raw&addr != 0:
				m.Kind = "qcow2-data"
				m.Parent = ref.ID
				m.Address = int64(raw&addr) + delta
				reader = t.host
			case t.backing:
				result.Record.State = h.Absent
				m.Kind = "qcow2-inherit"
				m.CurrentOnly = true
			default:
				m.Kind = "qcow2-unallocated"
				m.CurrentOnly = true
				state, why = c.Zero, "unallocated cluster without backing file"
			}
		}
		path = append(path, m)
		return result, nil
	}
	a, e := h.Inherit(ctx, v.lineage, v.tip, at, read)
	if e != nil {
		return at, e
	}
	if limit <= at || len(path) == 0 {
		return at, c.ErrCorrupt
	}
	last := len(path) - 1
	if a.Record.State == h.Unavailable {
		if reader != nil || path[last].Kind != "qcow2-inherit" || len(a.Path) != len(path)+1 {
			return at, c.ErrCorrupt
		}
		path[last].Kind = "qcow2-missing-parent"
		state, why = c.Missing, "QCOW2 backing image not supplied"
	} else if a.Record.State != h.Present || len(a.Path) != len(path) {
		return at, c.ErrCorrupt
	}
	wrap := func(p content.Piece) error {
		for i := last - 1; i >= 0; i-- {
			m := path[i]
			m.Parent = path[i+1].View
			m.Logical = p.Offset
			m.Address = p.Offset
			m.Next = p.Mapping
			p.Mapping = &m
		}
		if !content.ValidMapping(p.Mapping, p.Length) {
			return c.ErrBudget
		}
		return emit(p)
	}
	if reader != nil {
		e = content.MappedRead(ctx, reader, path[last], limit-at, wrap)
	} else {
		e = content.MappedVirtual(ctx, path[last], limit-at, state, why, wrap)
	}
	return limit, e
}

func (v *image) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if ctx == nil || emit == nil || !v.d.Read.Contains(w) {
		return c.ErrRange
	}
	for at := w.Offset; at < w.End(); {
		next, e := v.piece(ctx, at, w.End(), emit)
		if e != nil {
			return e
		}
		at = next
	}
	return ctx.Err()
}
