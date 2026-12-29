package xfs

import (
	"bytes"
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Some surviving slots commit the unlink, the clearing of the data
// fork and the final retirement separately. Never treat the unlinked
// image alone as the last linked version. Demand an exact pair.
func (s *scanner) splitUnlink(ctx context.Context, now inode, h []inode) (inode, *f.Finding, error) {
	var none inode
	if e := ctx.Err(); e != nil {
		return none, nil, e
	}
	d := s.d
	h, empty := beforeAllocation(h)
	if d.agblocks%8 != 0 || !d.cleanEndpoint || d.external || d.secondary || d.v4 || !d.plainRelease || d.rtBlocks != 0 || d.block != 4096 || d.inodeSize != 512 || d.activeTail != 0 || len(h) != 4 || now.gen == 0 || now.birth == 0 || now.size != 0 || now.count != 0 || now.realtime {
		return none, nil, nil
	}
	retired, clear, unlinked, linked := h[0], h[1], h[2], h[3]
	if _, ok := previous(now, []inode{retired, linked}); !ok {
		return none, nil, nil
	}
	if !retired.releaseMapped || retired.lsn >= d.logHead || retired.size != 0 || retired.count != 0 || retired.realtime || !linked.releaseMapped || linked.realtime || linked.links != 1 || linked.size <= 0 || linked.count != 1 || len(linked.body) != 16 {
		return none, nil, nil
	}
	if !(linked.lsn < unlinked.lsn && unlinked.lsn < clear.lsn && clear.lsn < retired.lsn) {
		return none, nil, nil
	}
	coreOnly := unlinked.coreOnly && checkedUnlinkSource(unlinked, h, d.logHead)
	for i, item := range h[1:3] {
		if !item.releaseMapped && !(i == 1 && coreOnly) || item.number != now.number || item.gen != linked.gen || item.birth != linked.birth || item.links != 0 || item.realtime || item.mode != regular || item.format != extents {
			return none, nil, nil
		}
	}
	if clear.size != 0 || clear.count != 0 || len(clear.body) != 0 || unlinked.size != linked.size || unlinked.count != linked.count || !coreOnly && !bytes.Equal(unlinked.body, linked.body) {
		return none, nil, nil
	}
	// A core-only unlink cannot stand in for a second extent image.
	// Require the retired, still indexed inode itself to retain the
	// exact mapping and no other nonzero extent record.
	if coreOnly && (len(now.body) < 16 || !bytes.Equal(now.body[:16], linked.body) || len(bytes.Trim(now.body[16:], "\x00")) != 0) {
		return none, nil, nil
	}
	ext, e := d.extent(linked.body)
	if e != nil || ext.logical != 0 || ext.unwritten || ext.length != (linked.size-1)/d.block+1 {
		return none, nil, nil
	}
	runs, e := d.mapping(ctx, linked, true)
	if e != nil {
		if isolated(e) {
			return none, nil, nil
		}
		return none, nil, e
	}
	if len(runs) != 1 || runs[0].State != f.Data || runs[0].Length != linked.size {
		return none, nil, nil
	}
	tag := owner(linked)
	w := f.Span{Offset: ext.physical * d.block, Length: ext.length * d.block}
	var seen uint8
	e = s.usage.Visit(ctx, d.m.View.Descriptor(), w, func(_ int, v u.Observation) error {
		if !v.Confirmed || v.At.Timeline != "xlog" || v.Kind != u.Claimed {
			return f.ErrGap
		}
		if v.At.Order < linked.lsn {
			return nil
		}
		if v.Owner != tag || v.Span != w {
			return f.ErrGap
		}
		switch v.At.Order {
		case linked.lsn:
			if seen&1 != 0 {
				return f.ErrGap
			}
			seen |= 1
		case unlinked.lsn:
			if seen&2 != 0 {
				return f.ErrGap
			}
			seen |= 2
		default:
			return f.ErrGap
		}
		return nil
	})
	if e != nil && !isolated(e) {
		return none, nil, e
	}
	if e != nil || (!coreOnly && seen != 3) || (coreOnly && seen != 1) {
		return none, nil, nil
	}
	a, e := s.splitTimeline(ctx)
	if e != nil {
		return none, nil, e
	}
	if a == nil {
		return none, nil, nil
	}
	if empty != 0 {
		if linked.forkBlocks != uint64(ext.length) {
			return none, nil, nil
		}
		if e = a.assigned(ctx, d, w, empty, linked.lsn); e != nil {
			if !isolated(e) {
				return none, nil, e
			}
			return none, nil, nil
		}
	}
	at := clear.lsn
	if e = a.freed(ctx, d, w, linked.lsn, at, true); e != nil {
		if !isolated(e) {
			return none, nil, e
		}
		at = retired.lsn
		if e = a.freed(ctx, d, w, linked.lsn, at, true); e != nil {
			if !isolated(e) {
				return none, nil, e
			}
			return none, nil, nil
		}
	}
	if empty != 0 {
		mapping := "unlink image"
		if coreOnly {
			mapping = "physical residue"
		}
		return linked, &f.Finding{Check: "XFS staged unlink", Result: "corroborated", Reason: fmt.Sprintf("empty inode %016x, assigned at linked image %016x, matching %s at unlink %016x, clear %016x, retired slot %016x, release %016x", empty, linked.lsn, mapping, unlinked.lsn, clear.lsn, retired.lsn, at)}, nil
	}
	if coreOnly {
		return linked, &f.Finding{Check: "XFS checkpointed unlink", Result: "corroborated", Reason: fmt.Sprintf("linked mapping %016x matches physical residue, core-only unlink %016x, empty fork %016x, retired slot %016x, allocation released at %016x", linked.lsn, unlinked.lsn, clear.lsn, retired.lsn, at)}, nil
	}
	return linked, &f.Finding{Check: "XFS split unlink", Result: "corroborated", Reason: fmt.Sprintf("linked and unlinked extents agree at %016x and %016x, empty fork %016x, surviving retired slot %016x, allocation released at %016x", linked.lsn, unlinked.lsn, clear.lsn, retired.lsn, at)}, nil
}

// Most scans have no split unlink. Collect an allocation timeline only
// on the first such candidate, or reuse the one already checked for the
// explicit released-chunk method. Never enumerate released chunks here.
func (s *scanner) splitTimeline(ctx context.Context) (*dataRelease, error) {
	d := s.d
	if x := d.releases; x != nil {
		if !x.complete || x.invalid {
			return nil, nil
		}
		return x.data, nil
	}
	if s.splitChecked {
		return s.splitSpace, nil
	}
	again := *d
	x := newReleaseIndex()
	again.releases = x
	x.data = newDataRelease(&again)
	// Only the checked allocation records are needed on this traversal.
	// No extra directory versions or candidate identities are imported.
	_, e := again.walkLog(ctx, func(logRecord) error { return nil })
	if e == nil && x.complete && !x.invalid && again.logHead == d.logHead {
		if e = x.data.finish(ctx, &again, s.hist); e == nil {
			s.splitSpace = x.data
		}
	}
	if e != nil && !isolated(e) {
		return nil, e
	}
	s.splitChecked = true
	return s.splitSpace, nil
}
