package xfs

import (
	"bytes"
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// A shorter current file is not proof of a truncation. The committed
// endpoints must describe the same linked incarnation. The newest
// one must independently agree with its physical home.
func cutVersions(now inode, h []inode, head uint64) (old inode, reservation uint64, ok bool) {
	// This profile accounts for every charged block as data. Reject
	// separate attribute allocations, including in intermediate records.
	if now.attributeCount != 0 {
		return
	}
	if a := now.attr; a != nil && (a.count != 0 || len(a.raw) == 0 || a.format != local && a.format != extents) {
		return
	}
	if len(h) > 4 {
		return
	}
	for _, v := range h {
		if v.attributeCount != 0 {
			return
		}
	}
	h, _, reservation = stagedFork(h)
	if len(h) != 2 || now.number == 0 || now.gen == 0 || now.birth == 0 ||
		now.lsn == 0 || now.lsn >= head || now.size < 0 || now.count > 21 ||
		now.mode != regular || now.format != extents || now.links != 1 || now.realtime {
		return
	}
	for _, v := range h {
		if !v.releaseMapped || v.coreOnly || v.number != now.number ||
			v.gen != now.gen || v.birth != now.birth || v.mode != regular ||
			v.links != 1 || v.realtime || v.format != extents || v.count > 21 ||
			uint64(len(v.body)) != 16*v.count {
			return
		}
	}
	cur, prev := h[0], h[1]
	if now.lsn != cur.lsn || now.size != cur.size || now.count != cur.count ||
		cur.forkBlocks != now.forkBlocks || !bytes.HasPrefix(now.body, cur.body) ||
		prev.size <= cur.size || prev.lsn == 0 || prev.lsn >= cur.lsn || prev.count == 0 {
		return
	}
	return prev, reservation, true
}

// Account for every block, including the unused part of the last one.
// In particular a hole or an aliased physical span must not be interpreted
// as a released copy. This profile only accepts direct, written extents.
func (d *disk) cutFork(ctx context.Context, in inode) ([]extent, error) {
	spans, e := d.fork(ctx, in)
	if e != nil {
		return nil, e
	}
	var blocks int64
	for i, r := range spans {
		if r.unwritten || r.logical != blocks || r.length < 1 {
			return nil, f.ErrGap
		}
		for _, other := range spans[:i] {
			if r.physical < other.physical+other.length && other.physical < r.physical+r.length {
				return nil, f.ErrGap
			}
		}
		blocks += r.length
	}
	if uint64(blocks) != in.forkBlocks || (in.size+d.block-1)/d.block != blocks {
		return nil, f.ErrGap
	}
	return spans, nil
}

func (s *scanner) cutPiece(ctx context.Context, old inode, since, reservation, retired uint64, r extent, skip int64) error {
	d := s.d
	a := d.releases.data
	full := f.Span{Offset: r.physical * d.block, Length: r.length * d.block}
	allocated := old.lsn
	token := ""
	if reservation != 0 {
		allocated = reservation
		token = preallocation(old, reservation, full)
	}
	if since == 0 || allocated < since || allocated == 0 || skip < 0 || skip >= r.length {
		return f.ErrGap
	}
	if allocated != since || reservation != 0 {
		if e := a.assignedTo(ctx, d, full, since, allocated, token); e != nil {
			return e
		}
	}
	part := f.Span{Offset: full.Offset + skip*d.block, Length: full.Length - skip*d.block}
	// Visit clips reservations to the query. The assignment above
	// corroborates the complete extent before this suffix is considered.
	if e := a.freedFrom(ctx, d, part, allocated, retired, true, token); e != nil {
		return e
	}
	who := owner(old)
	seen := false
	checks := 0
	e := s.usage.Visit(ctx, d.m.View.Descriptor(), part, func(_ int, v u.Observation) error {
		checks++
		if checks > 4096 || !v.Confirmed || v.Kind != u.Claimed || v.At.Timeline != "xlog" {
			return f.ErrGap
		}
		if v.At.Order < since {
			return nil
		}
		if seen || v.Owner != who || v.Span != part || v.At.Order != old.lsn {
			return f.ErrGap
		}
		seen = true
		return nil
	})
	if e != nil {
		return e
	}
	if !seen {
		return f.ErrGap
	}
	return nil
}

func (s *scanner) truncateObject(ctx context.Context, now inode, h []inode) (f.Object, bool, error) {
	var none f.Object
	d := s.d
	if now.mode != regular || len(h) < 2 || h[1].size <= now.size {
		return none, false, nil
	}
	old, stamp, ok := cutVersions(now, h, d.logHead)
	if !ok {
		return none, false, f.ErrGap
	}
	before, e := d.cutFork(ctx, old)
	if e != nil {
		return none, false, e
	}
	after, e := d.cutFork(ctx, now)
	if e != nil {
		return none, false, e
	}
	if len(after) > 0 && !strictExtentPrefix(before, after) {
		return none, false, f.ErrGap
	}
	live, e := d.mapping(ctx, now, false)
	if e != nil {
		return none, false, e
	}
	for _, r := range live {
		if r.State != f.Data {
			return none, false, f.ErrGap
		}
	}
	pos, e := d.inodeOffset(now.number)
	if e != nil {
		return none, false, e
	}
	home := uint64(pos/512) &^ 63
	x := d.releases
	if x.cancelled[home] != 0 || x.cancelled[home+32] != 0 {
		return none, false, f.ErrGap
	}
	since := x.created[home]
	// A still-indexed group can predate the entire journal (for
	// instance the group containing the root). In that case start
	// with its earliest committed inode image, never with an assumed
	// group-creation transaction. Require a witnessed release just
	// as for a group that was created in the observed timeline.
	firstImage := h[len(h)-1].lsn
	if since == 0 {
		since = firstImage
	}
	if firstImage < since {
		return none, false, f.ErrGap
	}
	first := int64(now.forkBlocks)
	var runs []f.Run
	if first > 0 {
		runs = append(runs, f.Run{Span: f.Span{Length: first * d.block}, State: f.Missing, Reason: "block retained by the current version; no historical bytes assumed"})
	}
	var kept int64
	for _, r := range before {
		if e := ctx.Err(); e != nil {
			return none, false, e
		}
		skip := max(int64(0), first-r.logical)
		if skip >= r.length {
			continue
		}
		start := (r.logical + skip) * d.block
		run := f.Run{Span: f.Span{Offset: start, Length: min(old.size, (r.logical+r.length)*d.block) - start}}
		if e := s.cutPiece(ctx, old, since, stamp, now.lsn, r, skip); e != nil {
			if !isolated(e) {
				return none, false, e
			}
			run.State = f.Missing
			run.Reason = "release or exclusive historical ownership unproven"
		} else {
			run.State = f.Data
			run.Member = d.m.ID
			run.Physical = (r.physical + skip) * d.block
			kept += run.Length
		}
		runs = append(runs, run)
	}
	if kept == 0 {
		return none, false, f.ErrGap
	}
	k := f.Key{Volume: d.id, Object: strconv.FormatUint(now.number, 10), Generation: strconv.FormatUint(uint64(old.gen), 10), Snapshot: fmt.Sprintf("before-truncate-%016x", old.lsn)}
	return f.Object{Key: k, Size: old.size, Status: f.Historical, RequirePartial: true, Runs: runs, Evidence: []f.Finding{
		{Check: "XFS before truncate", Result: "corroborated", Reason: fmt.Sprintf("linked inode %d, generation %d, birth %016x, size %d at %016x reduced to %d at %016x, current mapping matches physical slot", old.number, old.gen, old.birth, old.size, old.lsn, now.size, now.lsn)},
		{Check: "XFS released suffix", Result: "corroborated", Reason: fmt.Sprintf("%d bytes from separately released whole blocks at or beyond offset %d, still free and without a later observed claim", kept, first*d.block)},
		{Check: "historical ownership", Result: "unknown", Reason: "unlogged writes, original contents and prior name cannot be established from the release"},
	}}, true, nil
}
