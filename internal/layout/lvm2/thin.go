package lvm2

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type thinView struct {
	d              c.ViewDescriptor
	runs           []thinRun
	info           c.LVMThin
	allocated      map[uint64]thinAllocation
	data, external content.View
}

func (v *thinView) Descriptor() c.ViewDescriptor {
	d := v.d
	d.Parents = slices.Clone(d.Parents)
	return d
}

// Keep each request within the validated part of one leaf and 1 MiB.
// A single larger pool block is still read as before. Never round either
// end outwards or look up data from another mapping to fill a batch.
func (v *thinView) adjacent(r thinRun, block, physical uint64, first, remaining int64) int64 {
	const limit = 1 << 20
	n := first
	for next := uint64(1); block+next < r.hi && n < remaining; next++ {
		length := min(remaining-n, v.info.Chunk)
		if n > limit-length {
			break
		}
		candidate := physical + next
		if v.allocated[candidate/thinBitmapBlocks].check(candidate) != "" {
			break
		}
		n += length
	}
	return n
}

// Parent callbacks may start in the middle of a block or cover several
// blocks. Keep every mapping tied to its own 8-byte leaf value. A parent
// that already splits at smaller boundaries needs no evidence copies.
func thinEntries(ctx context.Context, start c.Mapping, unit int64, emit func(content.Piece) error) func(content.Piece) error {
	return func(p content.Piece) error {
		for at := p.Offset; at < p.End(); {
			if err := ctx.Err(); err != nil {
				return err
			}
			n := min(unit-at%unit, p.End()-at)
			piece := p
			if n != p.Length {
				var err error
				piece, err = p.Subspan(c.Span{Offset: at, Length: n})
				if err != nil {
					return err
				}
			}
			// MappedRead owns the head. Subspan owns all of its mapping nodes.
			piece.Mapping.Record = start.Record + 8*(at/unit-start.Logical/unit)
			if err := emit(piece); err != nil {
				return err
			}
			at += n
		}
		return nil
	}
}

func (v *thinView) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if emit == nil || !v.d.Read.Contains(w) {
		return c.ErrRange
	}
	unit := v.info.Chunk
	pos := sort.Search(len(v.runs), func(j int) bool { return v.runs[j].hi > uint64(w.Offset/unit) })
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		block, off := uint64(at/unit), at%unit
		n := min(w.End()-at, unit-off)
		for pos < len(v.runs) && v.runs[pos].hi <= block {
			pos++
		}
		m := c.Mapping{View: v.d.ID, Logical: at, Table: v.info.Metadata, Record: int64(v.info.Root) * thinPage}
		var src content.View
		var why string
		state := c.Missing
		if pos < len(v.runs) && v.runs[pos].lo <= block {
			r := v.runs[pos]
			m.Record = r.record
			if r.data < 0 {
				m.Kind = "thin-unknown"
				why = "thin mapping page unavailable"
			} else {
				step := block - r.lo
				physical := uint64(r.data) + step
				m.Record += 8 * int64(step)
				m.Address = int64(physical)*unit + off
				m.Parent = v.info.Data
				if why = v.allocated[physical/thinBitmapBlocks].check(physical); why == "" {
					m.Kind = "thin-data"
					src = v.data
					n = v.adjacent(r, block, physical, n, w.End()-at)
				} else {
					m.Kind = "thin-unverified"
				}
			}
		} else if v.external != nil && at < v.external.Descriptor().Read.Length {
			src = v.external
			n = min(n, v.external.Descriptor().Read.Length-at)
			m.CurrentOnly = true
			m.Kind, m.Parent, m.Address = "thin-external", v.info.External, at
		} else {
			m.CurrentOnly = true
			m.Kind = "thin-zero"
			state, why = c.Zero, "unmapped thin block in selected view"
		}
		if src != nil {
			send := emit
			if n > unit-off {
				send = thinEntries(ctx, m, unit, emit)
			}
			if e := content.MappedRead(ctx, src, m, n, send); e != nil {
				return e
			}
		} else {
			if e := content.MappedVirtual(ctx, m, n, state, why, emit); e != nil {
				return e
			}
		}
		at += n
	}
	return nil
}

// A thin snapshot has its own complete mapping tree. Origin identifies
// lineage only. No lookup ever falls through to another thin device.
func (m *mapper) thin(ctx context.Context, lv c.LVMVolume) (content.View, error) {
	s := lv.Segments[0]
	pool := m.volumes[s.Pool]
	if len(pool.Segments) != 1 || pool.Segments[0].Kind != "thin-pool" || len(pool.Issues) > 0 || pool.Size <= 0 {
		return nil, fmt.Errorf("%w: invalid thin pool", c.ErrGrant)
	}
	p := pool.Segments[0]
	dataLV, metaLV := m.volumes[p.Data], m.volumes[p.Metadata]
	if p.Unit <= 0 || s.Transaction > p.Transaction || pool.Size != dataLV.Size || s.External != "" && (s.External == p.Metadata || s.External == p.Data || s.External == s.Pool) {
		return nil, c.ErrGrant
	}
	for _, other := range m.proof.Group.LVs {
		for _, r := range other.Segments {
			if r.Pool == s.Pool && (r.Kind == "thin-merge" || r.Device == s.Device && other.Name != lv.Name) {
				return nil, fmt.Errorf("%w: ambiguous or merging thin device", c.ErrGrant)
			}
			if s.External != "" && (r.Data == s.External || r.Metadata == s.External) {
				return nil, c.ErrGrant
			}
			if r.Store != "" && (r.Store == p.Data || r.Store == p.Metadata || r.Store == s.External) {
				return nil, c.ErrGrant
			}
			if other.Name != pool.Name && (r.Metadata == p.Metadata || r.Data == p.Data || r.Metadata == p.Data || r.Data == p.Metadata) {
				return nil, c.ErrGrant
			}
		}
	}
	lineage := map[string]bool{lv.Name: true}
	for prev := s.Origin; prev != ""; {
		parent := m.volumes[prev]
		if lineage[prev] || len(parent.Issues) > 0 || len(parent.Segments) != 1 || parent.Segments[0].Kind != "thin" || parent.Segments[0].Pool != s.Pool || parent.Segments[0].External != s.External {
			return nil, fmt.Errorf("%w: inconsistent thin snapshot origin", c.ErrGrant)
		}
		lineage[prev] = true
		prev = parent.Segments[0].Origin
	}
	meta, e := m.base(ctx, metaLV, false)
	if e != nil {
		return nil, e
	}
	data, e := m.base(ctx, dataLV, false)
	if e != nil {
		return nil, e
	}
	var external content.View
	if s.External != "" {
		external, e = m.base(ctx, m.volumes[s.External], false)
		if e != nil {
			return nil, e
		}
	}
	info := c.LVMThin{Pool: pool.Name, Metadata: p.Metadata, Data: p.Data, Origin: s.Origin, External: s.External, Device: s.Device, Created: s.Transaction, Transaction: p.Transaction, Chunk: p.Unit, Capture: "unverified"}
	idx := thinIndex{meta: meta, proof: &info, digest: sha256.New(), seen: map[uint64]bool{}}
	if e = idx.super(ctx, dataLV.Size); e != nil {
		return nil, e
	}
	blocks := uint64(1 + (lv.Size-1)/p.Unit)
	if e = idx.device(ctx, blocks); e != nil {
		return nil, e
	}
	runs, e := idx.runs(ctx, blocks)
	if e != nil {
		return nil, e
	}
	allocated, e := idx.allocation(ctx, runs)
	if e != nil {
		return nil, e
	}
	idx.finish()
	if info.Unknown > 0 {
		reason(&m.proof.Issues, "thin mapping tree incomplete")
	}
	if info.Unverified > 0 {
		reason(&m.proof.Issues, "thin mapped data allocation not confirmed")
	}
	m.proof.Thin = &info
	d := m.d
	d.Read = c.Span{Length: lv.Size}
	d.Version += "/" + m.proof.Group.Digest + "/" + lv.ID + "/" + info.Digest
	return &thinView{d: d, info: info, runs: runs, allocated: allocated, data: data, external: external}, nil
}
