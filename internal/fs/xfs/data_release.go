package xfs

import (
	"context"
	"errors"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// In the ordinary data section, old inode clusters, directory pages,
// metadata buffers and file bytes all share a block address space.
// Never give a file permission to expose a logged metadata target.
// The allocation timeline additionally has to show exactly one release
// of each extent and of the former cluster, at the observed retirements.
type dataRelease struct {
	space   logSpace
	images  map[spaceImage]bool
	entries []u.Observation
	idx     *u.Index
	invalid bool
}
type spaceImage struct {
	ag  int64
	lsn uint64
}

const maxReleaseEntries = 1 << 18

func newDataRelease(d *disk) *dataRelease {
	a := &dataRelease{images: map[spaceImage]bool{}}
	a.space = logSpace{d: d, q: u.Query{Member: d.m.ID, Span: f.Span{Length: d.m.Size}}, later: map[int64]freeImage{}}
	a.space.seen = func(id int64, seq uint64) error {
		key := spaceImage{id, seq}
		if a.images[key] || len(a.images) >= maxReleaseEntries {
			return f.ErrGap
		}
		a.images[key] = true
		return nil
	}
	return a
}

func (a *dataRelease) add(v u.Observation) error {
	if len(a.entries) >= maxReleaseEntries {
		return f.ErrGap
	}
	a.entries = append(a.entries, v)
	return nil
}

func (a *dataRelease) reserve(start, length int64) error {
	return a.add(u.Observation{Span: f.Span{Offset: start, Length: length}, Kind: u.Reserved, Source: "XFS log metadata target", Confirmed: true})
}

func (a *dataRelease) observe(ctx context.Context, r logRecord) error {
	d := a.space.d
	for _, parts := range r.buffers {
		if len(parts) == 0 || len(parts[0]) < 20 {
			return f.ErrCorrupt
		}
		h := parts[0]
		n, start := uint64(le.Uint16(h[6:])), le.Uint64(h[8:])
		limit := uint64(d.blocks) * 8
		if n == 0 || n > limit || start > limit-n {
			return f.ErrCorrupt
		}
		if err := a.reserve(int64(start)*512, int64(n)*512); err != nil {
			return err
		}
	}
	for _, in := range r.inodes {
		if e := ctx.Err(); e != nil {
			return e
		}
		off, e := d.inodeOffset(in.number)
		if e != nil {
			return e
		}
		if e = a.reserve(off&^(8*d.block-1), 8*d.block); e != nil {
			return e
		}
		if in.realtime {
			return f.ErrGap
		}
		if in.mode == directory && in.format == local && in.count == 0 {
			continue
		}
		if !in.releaseMapped || in.format != extents || in.mode != 0 && in.mode != regular && in.mode != directory {
			return f.ErrGap
		}
		if in.count == 0 {
			continue
		}
		if in.mode == 0 {
			return f.ErrGap
		}
		ranges, e := d.fork(ctx, in)
		if e != nil {
			return e
		}
		for _, span := range ranges {
			start, n := span.physical*d.block, span.length*d.block
			// Normal file and directory claims are also checked by
			// the scanner. A historical unwritten fork still reserves
			// physical space; never treat it as an absent allocation.
			if in.mode == directory || span.unwritten {
				if e = a.reserve(start, n); e != nil {
					return e
				}
			}
		}
	}
	if e := a.space.observe(ctx, r, a.add); e != nil {
		return e
	}
	if a.space.incomplete {
		return f.ErrGap
	}
	return nil
}

func (a *dataRelease) finish(ctx context.Context, d *disk) error {
	if a.invalid || len(a.images) == 0 || !d.cleanEndpoint || d.activeTail != 0 {
		return f.ErrGap
	}
	for sector := range d.releases.created {
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := a.reserve(int64(sector)*512, 8*d.block); e != nil {
			return e
		}
	}
	var err error
	a.idx, err = u.New(d.m.View.Descriptor(), a.entries)
	a.entries = nil
	a.space.later = nil
	return err
}

// Require positive release evidence. The absence of a competing inode
// alone cannot establish the provenance of a formerly allocated block.
func (a *dataRelease) freed(ctx context.Context, d *disk, w f.Span, born, retired uint64, payload bool) error {
	if a == nil || a.invalid || a.idx == nil || born == 0 || retired <= born || !w.Valid() || w.End() > d.m.Size ||
		w.Offset%d.block != 0 || w.Length%d.block != 0 {
		return f.ErrGap
	}
	start, n := w.Offset/d.block, w.Length/d.block
	ag, local := start/d.agblocks, start%d.agblocks
	if ag >= int64(len(d.groups)) || n > d.agSize(ag)-local || d.overlapsLog(start, n) || !a.images[spaceImage{ag, born}] || !a.images[spaceImage{ag, retired}] {
		return f.ErrGap
	}
	g := &d.groups[ag]
	if !g.filesOK || !g.spaceOK {
		return f.ErrGap
	}
	if end, reserved := g.boundary(local, local+n); reserved || end != local+n {
		return f.ErrGap
	}
	i := sort.Search(len(g.extents), func(i int) bool { return g.extents[i].end > local })
	if i == len(g.extents) || g.extents[i].first > local || g.extents[i].end < local+n {
		return f.ErrGap
	}
	// Visit clips coalesced changes to w. A piece covering only part
	// of the requested range cannot corroborate the whole range.
	found := false
	scans := 0
	e := a.idx.Visit(ctx, d.m.View.Descriptor(), w, func(_ int, v u.Observation) error {
		scans++
		if scans > 4096 {
			return f.ErrGap
		}
		if v.Kind == u.Reserved {
			if payload {
				return f.ErrGap
			}
			return nil
		}
		if !v.Confirmed || v.At.Timeline != "xlog/"+d.id {
			return f.ErrGap
		}
		if v.At.Order < born || v.At.Order == born && v.Kind == u.Claimed {
			return nil
		}
		if found || v.Kind != u.Released || v.At.Order != retired || v.Span != w {
			return f.ErrGap
		}
		found = true
		return nil
	})
	if e != nil {
		return e
	}
	if !found {
		return f.ErrGap
	}
	return nil
}

func (s *scanner) checkDataRelease(ctx context.Context, r releaseRange, old inode, h []inode) (uint64, error) {
	d := s.d
	a := d.releases.data
	off, e := d.inodeOffset(r.number)
	if e != nil {
		return 0, e
	}
	chunk := f.Span{Offset: off &^ (8*d.block - 1), Length: 8 * d.block}
	if e = a.freed(ctx, d, chunk, r.created, r.cancelled, false); e != nil {
		return 0, e
	}
	spans, e := d.fork(ctx, old)
	if e != nil {
		return 0, e
	}
	if len(spans) != 1 || spans[0].unwritten || spans[0].logical != 0 || spans[0].length != (old.size-1)/d.block+1 {
		return 0, f.ErrGap
	}
	piece := f.Span{Offset: spans[0].physical * d.block, Length: spans[0].length * d.block}
	// The allocation change must occur in the retirement itself or
	// in its explicitly logged zero-link, zero-size, empty-fork step.
	// Both checks require one full release and no other transition.
	freed := h[0].lsn
	if e = a.freed(ctx, d, piece, r.created, freed, true); e != nil {
		if !errors.Is(e, f.ErrGap) || len(h) < 3 || h[1].size != 0 || h[1].count != 0 {
			return 0, e
		}
		freed = h[1].lsn
		if e = a.freed(ctx, d, piece, r.created, freed, true); e != nil {
			return 0, e
		}
	}
	// Include the final partial block, not just the file's logical bytes.
	tag := owner(old)
	e = s.usage.Visit(ctx, d.m.View.Descriptor(), piece, func(_ int, v u.Observation) error {
		if !v.Confirmed || v.At.Timeline != "xlog" || v.Kind != u.Claimed || v.At.Order >= r.created && v.Owner != tag {
			return f.ErrGap
		}
		return nil
	})
	return freed, e
}

func (a *dataRelease) capture(ctx context.Context, r logRecord) error {
	if a.invalid {
		return nil
	}
	if e := a.observe(ctx, r); e != nil {
		if !isolated(e) && !errors.Is(e, f.ErrBudget) {
			return e
		}
		a.invalid = true
		a.entries = nil
	}
	return nil
}
