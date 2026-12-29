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
	deferred deferredChunks
	unlinked []inode
	dirs     map[uint64]inode
	space    logSpace
	images   map[spaceImage]bool
	earliest map[int64]uint64
	entries  []u.Observation
	idx      *u.Index
	invalid  bool
}
type spaceImage struct {
	ag  int64
	lsn uint64
}

const maxReleaseEntries = 1 << 18

func newDataRelease(d *disk) *dataRelease {
	a := &dataRelease{images: map[spaceImage]bool{}, earliest: map[int64]uint64{}}
	a.space = logSpace{d: d, q: u.Query{Member: d.m.ID, Span: f.Span{Length: d.m.Size}}, later: map[int64]freeImage{}}
	a.space.seen = func(id int64, seq uint64) error {
		key := spaceImage{id, seq}
		if a.images[key] || len(a.images) >= maxReleaseEntries {
			return f.ErrGap
		}
		a.images[key] = true
		a.earliest[id] = seq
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
		w, e := d.bufferTarget(parts)
		if e != nil {
			return e
		}
		if err := a.reserve(w.Offset, w.Length); err != nil {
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
		cluster := 8 * d.block
		if d.narrowAlias() {
			cluster = 16 * d.block
		}
		if e = a.reserve(off&^(cluster-1), cluster); e != nil {
			return e
		}
		if in.realtime {
			return f.ErrGap
		}
		if err := a.checkDirectory(in); err != nil {
			return err
		}
		if in.mode == directory && (in.format == local && in.count == 0 || in.coreOnly) {
			continue
		}
		if in.mode == regular && in.coreOnly {
			if len(a.unlinked) >= maxReleaseEntries {
				return f.ErrBudget
			}
			a.unlinked = append(a.unlinked, in)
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
		var covered uint64
		for _, span := range ranges {
			if in.mode == directory {
				if span.unwritten {
					return f.ErrGap
				}
				covered += uint64(span.length)
			}
			start, n := span.physical*d.block, span.length*d.block
			// Normal file and directory claims are also checked by
			// the scanner. A historical unwritten fork still reserves
			// physical space; never treat it as an absent allocation.
			if span.unwritten && in.mode == regular {
				w := f.Span{Offset: start, Length: n}
				if e = a.add(u.Observation{Span: w, Kind: u.Reserved, Source: "XFS unwritten extent", Confirmed: true, Owner: preallocation(in, in.lsn, w)}); e != nil {
					return e
				}
			} else if in.mode == directory {
				if e = a.reserve(start, n); e != nil {
					return e
				}
			}
		}
		if in.mode == directory && covered != in.forkBlocks {
			return f.ErrGap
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

func (a *dataRelease) finish(ctx context.Context, d *disk, hist map[uint64][]inode) error {
	for _, v := range a.unlinked {
		if e := ctx.Err(); e != nil {
			return e
		}
		if !checkedUnlinkSource(v, hist[v.number], d.logHead) {
			return f.ErrGap
		}
	}
	a.unlinked = nil
	a.deferred.completionID = 0
	a.deferred.next = freeWitness{}
	if len(a.dirs) != 0 || a.invalid || len(a.images) == 0 || !d.cleanEndpoint || d.activeTail != 0 {
		return f.ErrGap
	}
	for sector := range d.releases.created {
		if e := ctx.Err(); e != nil {
			return e
		}
		allocation := 8 * d.block
		if d.narrowAlias() {
			allocation = 32 * d.block
		}
		if e := a.reserve(int64(sector)*512, allocation); e != nil {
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
	return a.freedFrom(ctx, d, w, born, retired, payload, "")
}
func (a *dataRelease) freedFrom(ctx context.Context, d *disk, w f.Span, born, retired uint64, payload bool, token string) error {
	return a.freedReservations(ctx, d, w, born, retired, payload, singleReservation(token))
}
func (a *dataRelease) freedReservations(ctx context.Context, d *disk, w f.Span, born, retired uint64, payload bool, keys reservationKeys) error {
	if len(keys) > 21 || a == nil || a.invalid || a.idx == nil || d.block <= 0 || d.agblocks <= 0 || born == 0 || retired <= born || !w.Valid() || w.End() > d.m.Size ||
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
			if payload && keys.match(v, w) == 0 {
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

func (s *scanner) checkDataRelease(ctx context.Context, r releaseRange, old inode, h []inode) ([]uint64, error) {
	d := s.d
	a := d.releases.data
	h, _, chain := releaseFork(h, d.block)
	off, e := d.inodeOffset(r.number)
	if e != nil {
		return nil, e
	}
	chunk := f.Span{Offset: off &^ (8*d.block - 1), Length: 8 * d.block}
	times := a.homeTiming(d, r)
	if e = a.freed(ctx, d, chunk, r.created, times.done, false); e != nil {
		return nil, e
	}
	if times.follow != 0 {
		// The second intent must explain an independent change in the
		// same log. It is not permission to shift any file's release.
		other := f.Span{Offset: times.otherStart * d.block, Length: times.otherLength * d.block}
		if e = a.freed(ctx, d, other, times.done, times.follow, true); e != nil {
			return nil, e
		}
	}
	spans, e := d.fork(ctx, old)
	if e != nil {
		return nil, e
	}
	// A 512-byte V5 inode holds at most 21 inline data extents.
	// No holes, shared sectors or unexplained tail allocations. Adjacent
	// extents can be covered by one coalesced release observation.
	if len(spans) < 1 || len(spans) > 21 || old.size <= 0 {
		return nil, f.ErrGap
	}
	tag := owner(old)
	total := int64(0)
	pieces := make([]f.Span, 0, len(spans))
	for _, span := range spans {
		if span.unwritten || span.logical != total || span.length < 1 {
			return nil, f.ErrGap
		}
		total += span.length
		piece := f.Span{Offset: span.physical * d.block, Length: span.length * d.block}
		for _, prior := range pieces {
			if prior.Offset < piece.End() && piece.Offset < prior.End() {
				return nil, f.ErrGap
			}
		}
		if old.lsn != r.created {
			allocated, keys := chain.claims(old, len(pieces), piece)
			if len(chain) != 0 && len(keys) == 0 {
				return nil, f.ErrGap
			}
			if e := a.assignedReservations(ctx, d, piece, r.created, allocated, keys); e != nil {
				return nil, e
			}
		}
		pieces = append(pieces, piece)
		// Include the final partial block, not just the file's logical bytes.
		count := 0
		e = s.usage.Visit(ctx, d.m.View.Descriptor(), piece, func(_ int, v u.Observation) error {
			count++
			if count > 4096 || !v.Confirmed || v.At.Timeline != "xlog" || v.Kind != u.Claimed || v.At.Order >= r.created && v.Owner != tag {
				return f.ErrGap
			}
			return nil
		})
		if e != nil {
			return nil, e
		}
	}
	if total != (old.size-1)/d.block+1 || old.lsn != r.created && old.forkBlocks != uint64(total) {
		return nil, f.ErrGap
	}
	// Tail extents may be released before the prefix. Check each extent
	// against a witnessed step where the fork no longer includes it.
	// Freeing can lag the fork change until the final retirement.
	if len(h) < 2 || len(h) > 10 {
		return nil, f.ErrGap
	}
	stamps := make([]uint64, 0, len(pieces))
	for i, piece := range pieces {
		allocated, keys := chain.claims(old, i, piece)
		var stamp uint64
		for _, step := range h[:len(h)-1] {
			if step.size != 0 || step.count > uint64(i) {
				break
			}
			if e = a.freedReservations(ctx, d, piece, allocated, step.lsn, true, keys); e == nil {
				stamp = step.lsn
				break
			}
			if !errors.Is(e, f.ErrGap) {
				return nil, e
			}
		}
		if stamp == 0 || i > 0 && stamp > stamps[i-1] {
			return nil, f.ErrGap
		}
		stamps = append(stamps, stamp)
	}
	return stamps, nil
}

func (a *dataRelease) capture(ctx context.Context, r logRecord) error {
	if a.invalid {
		return nil
	}
	a.deferred.observe(a.space.d, r)
	if e := a.observe(ctx, r); e != nil {
		if !isolated(e) && !errors.Is(e, f.ErrBudget) {
			return e
		}
		a.invalid = true
		a.entries = nil
	}
	return nil
}
