package xfs

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// An unlinked regular file may receive additional core updates after
// its mapping was cleared and before its inode slot was retired. They
// establish no payload. Check every such record against the same slot
// and the same generation, keeping the first clear for the link proof.
// Never edit the history used by the claim index or other methods.
func retirementClears(h []inode) ([]inode, string) {
	if len(h) < 5 || len(h) > 17 {
		return nil, ""
	}
	first := h[1]
	end := 1
	for end < len(h) && h[end].size == 0 {
		v := h[end]
		if end > 4 || v.number != first.number || v.gen != first.gen || v.birth != first.birth ||
			v.lsn == 0 || v.lsn >= h[end-1].lsn || v.mode != regular || v.format != extents ||
			v.count != 0 || v.links != 0 || v.attributeCount != 0 || v.forkBlocks != 0 ||
			!v.releaseMapped || v.coreOnly || v.linkedCore || v.realtime || len(v.body) != 0 {
			return nil, ""
		}
		end++
	}
	if end < 2 || end == len(h) || h[end].lsn >= h[end-1].lsn {
		return nil, ""
	}
	if end == 2 {
		return h, ""
	}
	out := make([]inode, 1, len(h)-end+2)
	out[0] = h[0]
	out = append(out, h[end-1:]...)
	return out, fmt.Sprintf(", %d checked empty forks through %016x", end-1, first.lsn)
}

// An unlinked file can be cleared in one commit and its slot retired in
// another. Match the generation, every observed core, the single earlier
// mapping and the surviving physical slot before considering either case.
func retirementPrefix(now inode, h []inode, head uint64) bool {
	if len(h) < 5 || len(h) > 14 || now.number == 0 || now.gen == 0 || now.birth == 0 || now.lsn == 0 || now.lsn >= head || now.links != 0 || now.mode != 0 || now.format != extents || now.realtime || now.attributeCount != 0 || now.forkBlocks != 0 || now.size != 0 || now.count != 0 || len(now.body) < 16 {
		return false
	}
	end, clear, unlink, first := h[0], h[1], h[2], h[len(h)-1]
	if _, ok := previous(now, []inode{end, first}); !ok {
		return false
	}
	if !end.releaseMapped || end.coreOnly || end.linkedCore || end.realtime || end.format != extents || end.size != 0 || end.count != 0 || end.attributeCount != 0 || end.forkBlocks != 0 || len(end.body) != 0 {
		return false
	}
	if !clear.releaseMapped || clear.coreOnly || clear.linkedCore || clear.links != 0 || clear.size != 0 || clear.count != 0 || clear.forkBlocks != 0 || len(clear.body) != 0 {
		return false
	}
	if !unlink.coreOnly || unlink.releaseMapped || unlink.linkedCore || unlink.links != 0 || len(unlink.body) != 0 {
		return false
	}
	if first.links == 0 || !first.releaseMapped || first.coreOnly || first.linkedCore || first.size <= 0 || first.count != 1 || first.forkBlocks == 0 || len(first.body) != 16 {
		return false
	}
	for i := 1; i < len(h); i++ {
		v := h[i]
		if v.number != now.number || v.lsn == 0 || v.lsn >= h[i-1].lsn || v.birth != now.birth || v.gen == 0 || v.gen+1 != now.gen || v.mode != regular || v.format != extents || v.realtime || v.attributeCount != 0 {
			return false
		}
		if i >= 2 && (v.size != first.size || v.count != 1 || v.forkBlocks != first.forkBlocks) {
			return false
		}
	}
	return bytes.Equal(now.body[:16], first.body) && len(bytes.TrimRight(now.body[16:], "\x00")) == 0
}

func (d *disk) canCheckRetirement() bool {
	return d.aliasRelease && d.reflink && d.block == 4096 && d.inodeSize == 512 && d.agblocks%8 == 0 && !d.v4 && !d.external && !d.secondary && d.rtBlocks == 0 && d.cleanEndpoint && d.activeTail == 0
}

// A core-only unlink is never itself evidence of a shared extent.
// Require a second complete mapping in the same commit as the clone.
func sharedRetirementChain(now inode, h []inode, head uint64) bool {
	if len(h) != 5 || !retirementPrefix(now, h, head) {
		return false
	}
	last, first := h[3], h[4]
	return first.links == 1 && last.links == 1 && last.releaseMapped && !last.coreOnly && !last.linkedCore && bytes.Equal(last.body, first.body)
}

// Return the unavailable physical interval only when the current map
// consists of two free pieces around one interior allocation. The middle
// is never exported by the retired object, including on a partial run.
func sharedInterior(runs []f.Run, whole f.Span, member string) (f.Span, bool) {
	if !whole.Valid() || len(runs) != 3 {
		return f.Span{}, false
	}
	a, m, z := runs[0], runs[1], runs[2]
	if !a.Span.Valid() || !m.Span.Valid() || !z.Span.Valid() || a.Offset != 0 || m.Offset != a.End() || z.Offset != m.End() || z.End() != whole.Length {
		return f.Span{}, false
	}
	if a.State != f.Data || z.State != f.Data || m.State != f.Missing || a.Member != member || z.Member != member || a.Physical != whole.Offset || z.Physical != whole.Offset+z.Offset {
		return f.Span{}, false
	}
	return f.Span{Offset: whole.Offset + m.Offset, Length: m.Length}, true
}

// Require exactly two whole-file claims and one separate, simultaneous
// owner of the excluded range. Visit clips spans, so the claimant's full
// fork and its current identity are checked below as well.
func (s *scanner) sharedClaims(ctx context.Context, h []inode, whole, held f.Span) (uint64, error) {
	last, first := h[3], h[4]
	who := owner(last)
	var marks uint8
	var peer uint64
	e := s.usage.Visit(ctx, s.d.m.View.Descriptor(), whole, func(_ int, v u.Observation) error {
		if !v.Confirmed || v.Kind != u.Claimed || v.At.Timeline != "xlog" {
			return f.ErrGap
		}
		if v.Owner == who && v.Span == whole {
			switch {
			case v.At.Order == first.lsn && marks&1 == 0:
				marks |= 1
			case v.At.Order == last.lsn && marks&2 == 0:
				marks |= 2
			default:
				return f.ErrGap
			}
			return nil
		}
		if peer != 0 || v.Span != held || v.At.Order != last.lsn {
			return f.ErrGap
		}
		id, _, ok := strings.Cut(v.Owner, "/")
		n, err := strconv.ParseUint(id, 10, 64)
		if !ok || err != nil || n == 0 || n == last.number || len(s.hist[n]) != 1 || owner(s.hist[n][0]) != v.Owner {
			return f.ErrGap
		}
		peer = n
		return nil
	})
	if e != nil {
		return 0, e
	}
	if marks != 3 || peer == 0 {
		return 0, f.ErrGap
	}
	return peer, nil
}

// A matching live regular file must account for every byte of the
// withheld range without using the retired file to infer its layout.
func (s *scanner) verifySharedPeer(ctx context.Context, n, lsn uint64, held f.Span) error {
	d := s.d
	if !d.allocated(n) || len(s.hist[n]) != 1 {
		return f.ErrGap
	}
	old := s.hist[n][0]
	if old.number != n || !old.releaseMapped || old.coreOnly || old.lsn != lsn || old.gen == 0 || old.birth == 0 || len(old.body) != 16 {
		return f.ErrGap
	}
	in, e := d.inodeAt(ctx, n)
	if e != nil {
		return e
	}
	for _, v := range []inode{old, in} {
		if v.gen != old.gen || v.birth != old.birth || v.lsn != old.lsn || v.mode != regular || v.format != extents || v.realtime || v.attributeCount != 0 || v.links != 1 || v.count != 1 || v.size != held.Length || v.forkBlocks != uint64(held.Length/d.block) || len(v.body) < 16 || !bytes.Equal(v.body[:16], old.body) {
			return f.ErrGap
		}
	}
	x, e := d.extent(old.body)
	if e != nil || x.unwritten || x.logical != 0 || x.physical*d.block != held.Offset || x.length*d.block != held.Length {
		return f.ErrGap
	}
	peer, e := d.mapping(ctx, in, false)
	if e != nil {
		return e
	}
	if len(peer) != 1 || peer[0].State != f.Data || peer[0].Member != d.m.ID || peer[0].Physical != held.Offset || peer[0].Offset != 0 || peer[0].Length != held.Length {
		return f.ErrGap
	}
	return nil
}

func (s *scanner) sharedRetirement(ctx context.Context, now inode, h []inode) (inode, *f.Finding, error) {
	var none inode
	d := s.d
	h, detail := retirementClears(h)
	if !d.canCheckRetirement() || s.usage == nil || !sharedRetirementChain(now, h, d.logHead) {
		return none, nil, nil
	}
	last := h[3]
	links := s.links[now.number]
	if len(links) != 1 || links[0].Proven || links[0].Visibility != f.Deleted || links[0].Parent == "" {
		return none, nil, nil
	}
	event := links[0].Change
	if event.Timeline != "xlog" || event.Kind != f.LastUnlink || event.Changed != h[2].lsn || event.Observed < last.lsn || event.Observed >= event.Changed {
		return none, nil, nil
	}
	x, e := d.extent(last.body)
	if e != nil || x.unwritten || x.logical != 0 || x.length*d.block != last.size || uint64(x.length) != last.forkBlocks {
		return none, nil, nil
	}
	runs, e := d.mapping(ctx, last, true)
	if e != nil {
		if isolated(e) {
			return none, nil, nil
		}
		return none, nil, e
	}
	whole := f.Span{Offset: x.physical * d.block, Length: last.size}
	held, ok := sharedInterior(runs, whole, d.m.ID)
	if !ok {
		return none, nil, nil
	}
	peer, e := s.sharedClaims(ctx, h, whole, held)
	if e == nil {
		e = s.verifySharedPeer(ctx, peer, last.lsn, held)
	}
	if e != nil {
		if isolated(e) {
			return none, nil, nil
		}
		return none, nil, e
	}
	return last, &f.Finding{Check: "XFS shared retirement", Result: "corroborated", Reason: fmt.Sprintf("two linked images %016x and %016x match the retired slot, final unlink %016x, empty fork %016x, withheld %d bytes at file offset %d still mapped by inode %d", h[4].lsn, last.lsn, h[2].lsn, h[1].lsn, held.Length, held.Offset-whole.Offset, peer) + detail}, nil
}
