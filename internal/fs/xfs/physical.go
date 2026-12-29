package xfs

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Retiring a complete chunk can remove all 64 slots from the inode
// index without overwriting their former contents. Use the log as a
// list of addresses to check, never as the source of the data mapping.
func (s *scanner) preparePhysical(ctx context.Context) error {
	d := s.d
	if d.v4 || d.secondary || d.external || d.rtBlocks != 0 || !d.sparse || !d.cleanEndpoint || d.logHead == 0 || d.activeTail != 0 ||
		d.inopb == 0 || d.inopb > 64 || 64%d.inopb != 0 {
		s.issues = append(s.issues, f.Finding{Check: "XFS physical inode", Result: "incomplete", Reason: "requires an aligned V5 sparse inode layout, primary header, clean internal log and no realtime member"})
		return nil
	}
	if d.physMeta != nil {
		d.physMeta.ranges = normalizeRegions(d.physMeta.ranges)
	}
	for n, h := range s.hist {
		if e := ctx.Err(); e != nil {
			return e
		}
		if n == 0 || n == d.root || n == d.rbm || n == d.rsum || slices.Contains(d.quotas[:], n) {
			continue
		}
		home, ok := d.detachedHome(n)
		if !ok {
			continue
		}
		if len(s.oldHomes) >= 1<<19 {
			return f.ErrBudget
		}
		s.oldHomes = append(s.oldHomes, home)
		if len(h) < 2 || h[0].mode != 0 || h[0].links != 0 {
			continue
		}
		s.physical = append(s.physical, n)
	}
	slices.Sort(s.oldHomes)
	s.oldHomes = slices.Compact(s.oldHomes)
	slices.Sort(s.physical)
	return ctx.Err()
}

// All positions here are in filesystem blocks. A hole in a sparse
// inobt row does not count as an independent, retired chunk.
func (d *disk) detachedHome(n uint64) (int64, bool) {
	pos, e := d.inodeOffset(n &^ 63)
	if e != nil {
		return 0, false
	}
	first := pos / d.block
	id, at := first/d.agblocks, first%d.agblocks
	width := 64 / d.inopb
	if at > d.agSize(id)-width || d.overlapsLog(first, width) {
		return 0, false
	}
	g := &d.groups[id]
	if !g.spaceOK || !g.filesOK || g.refUnknown || g.mapUnknown {
		return 0, false
	}
	low := at * d.inopb
	i := sort.Search(len(g.inodes), func(i int) bool { return int64(g.inodes[i].first)+64 > low })
	if i < len(g.inodes) && int64(g.inodes[i].first) < low+64 {
		return 0, false
	}
	if end, system := g.boundary(at, at+width); system || end != at+width {
		return 0, false
	}
	if end, free := g.owners.free(at, at+width); !free || end != at+width {
		return 0, false
	}
	for i := at; i < at+width; i++ {
		if free, e := g.unused(i); e != nil || !free {
			return 0, false
		}
	}
	return first, true
}

// Require independent agreement on a linked incarnation and on all
// mapping bytes. The log may omit the fork on a link-count-only change.
func physicalHistory(in inode, h []inode, head uint64) bool {
	if len(h) < 2 || len(h) > 10 || in.mode != regular || in.links == 0 || in.realtime || in.gen == 0 || in.size <= 0 ||
		in.format != extents || in.count == 0 || in.count > uint64(len(in.body)/16) || in.lsn == 0 || in.birth == 0 {
		return false
	}
	last, old := h[0], h[len(h)-1]
	if last.mode != 0 || last.links != 0 || last.number != in.number || last.gen == 0 || last.gen != in.gen+1 || last.birth != in.birth ||
		last.size != 0 || last.count != 0 || last.lsn <= in.lsn || last.lsn >= head {
		return false
	}
	records := in.body[:16*in.count]
	if old.number != in.number || old.mode != regular || old.format != extents || old.gen != in.gen || old.birth != in.birth ||
		old.links != in.links || old.size != in.size || old.count != in.count || old.lsn != in.lsn || old.realtime || !bytes.Equal(old.body, records) {
		return false
	}
	limit := last.lsn
	for i, v := range h[1 : len(h)-1] {
		if v.number != in.number || v.birth != in.birth || v.gen != in.gen || v.realtime || v.links != 0 || v.mode != regular || v.format != extents || v.lsn <= in.lsn || v.lsn >= limit {
			return false
		}
		limit = v.lsn
		if v.size == 0 {
			if v.count >= in.count || v.count*16 != uint64(len(v.body)) || !bytes.Equal(v.body, records[:len(v.body)]) ||
				i > 0 && (h[i].size != 0 || h[i].count >= v.count) {
				return false
			}
		} else if v.size != in.size || v.count != in.count || len(v.body) != 0 && !bytes.Equal(v.body, records) {
			return false
		}
	}
	return true
}

func (s *scanner) physicalFork(ctx context.Context, in inode, raw []byte) bool {
	d := s.d
	spans, e := d.fork(ctx, in)
	if e != nil {
		return false
	}
	var cursor int64
	width := 64 / d.inopb
	for _, r := range spans {
		if r.unwritten || r.logical != cursor {
			return false
		}
		if !d.groups[r.physical/d.agblocks].filesOK {
			return false
		}
		if d.physMeta != nil {
			end := r.physical + r.length
			if lim, hit := regionBoundary(d.physMeta.ranges, r.physical, end); hit || lim != end {
				return false
			}
		}
		cursor += r.length
		i := sort.Search(len(s.oldHomes), func(i int) bool { return s.oldHomes[i]+width > r.physical })
		if i < len(s.oldHomes) && s.oldHomes[i] < r.physical+r.length {
			return false
		}
	}
	if cursor != (in.size-1)/d.block+1 || u64(raw, 64) != uint64(cursor) {
		return false
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].physical < spans[j].physical })
	for j := 1; j < len(spans); j++ {
		if spans[j-1].physical+spans[j-1].length > spans[j].physical {
			return false
		}
	}
	return true
}

func (s *scanner) physicalObject(ctx context.Context, n uint64) (f.Object, bool, error) {
	var none f.Object
	d := s.d
	if e := ctx.Err(); e != nil {
		return none, false, e
	}
	// When both methods were requested, prefer an independently
	// successful release proof and suppress a second copy.
	i := sort.Search(len(s.released), func(i int) bool { return s.released[i].number >= n })
	if i < len(s.released) && s.released[i].number == n {
		if _, ok, e := s.releasedObject(ctx, s.released[i]); ok || e != nil && !isolated(e) {
			return none, false, e
		}
	}
	start, ok := d.detachedHome(n)
	if !ok {
		return none, false, nil
	}
	pos, e := d.inodeOffset(n)
	if e != nil {
		return none, false, e
	}
	b, e := d.read(ctx, pos, d.inodeSize)
	if e != nil {
		return none, false, e
	}
	in, e := d.diskInode(n, pos, b)
	if e != nil {
		return none, false, e
	}
	if a := in.attr; a != nil && (a.count != 0 || len(a.raw) == 0 || a.format != local && a.format != extents) {
		return none, false, f.ErrCorrupt
	}
	h := s.hist[n]
	search := s.methods&physicalSearch != 0
	if search && !d.searchIdentity(in) {
		return none, false, f.ErrCorrupt
	}
	if (!search || len(h) > 0) && (!physicalHistory(in, h, d.logHead) || h[len(h)-1].forkBlocks != u64(b, 64)) {
		return none, false, f.ErrCorrupt
	}
	if !s.physicalFork(ctx, in, b) {
		return none, false, f.ErrCorrupt
	}
	after := logged(in)
	after.Order--
	home := f.Span{Length: 64 * d.inodeSize}
	_, conflict, e := s.usage.RestrictDeleted(ctx, d.m, after, owner(in), []f.Run{{Span: home, Member: d.m.ID, Physical: start * d.block, State: f.Data}})
	if e != nil || conflict != 0 {
		return none, false, e
	}
	runs, e := d.mapping(ctx, in, true)
	if e != nil {
		return none, false, e
	}
	runs, _, e = s.usage.RestrictDeleted(ctx, d.m, after, owner(in), runs)
	if e != nil {
		return none, false, e
	}
	if search {
		runs, _, e = s.searchClaims.RestrictDeleted(ctx, d.m, u.Stamp{Timeline: "xfs-physical"}, owner(in), runs)
		if e != nil {
			return none, false, e
		}
	}
	var available int64
	for _, r := range runs {
		if r.State == f.Data {
			available += r.Length
		}
	}
	if available == 0 {
		return none, false, nil
	}
	if search {
		return s.searchedObject(in, pos, runs), true, nil
	}
	key := f.Key{Volume: d.id, Object: strconv.FormatUint(n, 10), Generation: strconv.FormatUint(uint64(in.gen), 10), Snapshot: fmt.Sprintf("physical-%016x", in.lsn)}
	return f.Object{Key: key, Size: in.size, Status: f.Historical, Runs: runs, RequirePartial: true, Evidence: []f.Finding{
		{Check: "XFS physical inode", Result: "corroborated", Reason: fmt.Sprintf("former inode %d at byte %d, checked CRC and identity, entire chunk absent from inode tree and free", n, pos)},
		{Check: "XFS physical history", Result: "corroborated", Reason: fmt.Sprintf("generation %d, birth %016x, size and %d extent records match linked log image %016x, retirement %016x", in.gen, in.birth, in.count, in.lsn, h[0].lsn)},
		{Check: "historical ownership", Result: "unknown", Reason: "remaining ranges free with no observed later claim, intervening writes and original contents unproven"},
	}}, true, nil
}
