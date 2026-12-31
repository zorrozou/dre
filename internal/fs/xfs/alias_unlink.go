package xfs

import (
	"bytes"
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// A rename or a hard-link update can leave several committed images
// before the final unlink. Require unchanged physical extents, a
// separately witnessed clear and retirement, and a matching slot.
func aliasChain(now inode, h []inode, head uint64) bool {
	if len(h) < 4 || len(h) > 12 || now.gen == 0 || now.birth == 0 || now.lsn == 0 ||
		now.lsn >= head || now.count != 0 || now.size != 0 || now.forkBlocks != 0 || now.realtime || now.mode != 0 || now.format != extents || now.links != 0 {
		return false
	}
	end, clear, unlinked, last := h[0], h[1], h[2], h[3]
	if _, ok := previous(now, []inode{end, last}); !ok {
		return false
	}
	if !end.releaseMapped || end.format != extents || end.realtime || end.size != 0 || end.count != 0 || end.forkBlocks != 0 ||
		len(end.body) != 0 || unlinked.links != 0 || clear.links != 0 || clear.size != 0 || clear.count != 0 || clear.forkBlocks != 0 || len(clear.body) != 0 ||
		last.links != 1 || last.size <= 0 || last.count != 1 || len(last.body) != 16 || last.forkBlocks == 0 ||
		len(now.body) < 16 || now.attributeCount != 0 || end.attributeCount != 0 || len(bytes.TrimRight(now.body[16:], "\x00")) != 0 {
		return false
	}
	for i := 1; i < len(h); i++ {
		v := h[i]
		if v.number != now.number || v.birth != now.birth || v.gen == 0 || v.gen+1 != now.gen ||
			!v.releaseMapped || v.coreOnly || v.mode != regular || v.format != extents || v.realtime ||
			v.attributeCount != 0 || v.lsn == 0 || v.lsn >= h[i-1].lsn {
			return false
		}
		if i == 1 {
			continue
		}
		if i >= 3 && v.links == 0 || v.size != last.size || v.count != 1 || v.forkBlocks != last.forkBlocks || !bytes.Equal(v.body, last.body) {
			return false
		}
	}
	return true
}

// Some terminals have cleared the entire fork. A blank body is not
// evidence. Corroborate the two distinct names across the final rename
// and the unlink, with an identical full mapping on both sides.
func (s *scanner) aliasSlotProof(now inode, h []inode) string {
	if len(now.body) < 16 || len(h) < 4 {
		return ""
	}
	if bytes.Equal(now.body[:16], h[3].body) {
		return "physical extent residue agrees"
	}
	if len(h) < 5 || len(bytes.TrimRight(now.body, "\x00")) != 0 || h[4].links != 1 {
		return ""
	}
	var before, after f.Link
	for _, l := range s.links[now.number] {
		v := l.Change
		if l.Visibility != f.Deleted || l.Proven || v.Timeline != "xlog" || l.Parent == "" {
			continue
		}
		if v.Kind == f.AliasRemoved && v.Changed == h[3].lsn && v.Observed >= h[4].lsn && v.Observed < v.Changed {
			if before.Parent != "" {
				return ""
			}
			before = l
		}
		if v.Kind == f.LastUnlink && v.Observed == h[3].lsn && v.Changed == h[2].lsn {
			if after.Parent != "" {
				return ""
			}
			after = l
		}
	}
	if before.Parent == "" || before.Parent != after.Parent || before.Path == after.Path && before.Original == after.Original {
		return ""
	}
	return "empty physical fork, separate directory entries corroborate the linked and unlinked images"
}

func (s *scanner) aliasUnlink(ctx context.Context, now inode, h []inode) (inode, *f.Finding, error) {
	var none inode
	if e := ctx.Err(); e != nil {
		return none, nil, e
	}
	d := s.d
	var repeats []inode
	var requireNames bool
	if d.reflink && (d.aliasRelease || d.wideRelease) {
		h, repeats = aliasClears(now, h)
		// The old residue/rename path accepted only three or four records
		// before clearing. Other shapes need the full directory proof.
		requireNames = len(repeats) != 0 && (len(h) < 5 || len(h) > 6)
	}
	var empty uint64
	// A separately committed empty creation can precede the first
	// complete mapping. It supplies no contents and cannot bridge a change
	// of generation, a partial fork or an older non-empty version.
	if (d.aliasRelease || d.wideRelease) && len(h) >= 5 {
		h, empty = linkedCreation(h)
	}
	if (!d.wideRelease && !d.plainRelease && !d.aliasRelease) || d.v4 || d.external || d.secondary || d.rtBlocks != 0 || !d.cleanEndpoint ||
		d.activeTail != 0 || d.block != 4096 && !d.narrowAlias() || d.inodeSize != 512 || d.agblocks%8 != 0 || !aliasChain(now, h, d.logHead) {
		return none, nil, nil
	}
	var proof string
	staged := false
	if !requireNames && (empty == 0 || len(h) == 5) {
		proof = s.aliasSlotProof(now, h)
	}
	if proof == "" {
		var err error
		proof, err = s.finalNames(ctx, now, h)
		if err != nil {
			return none, nil, err
		}
	}
	if proof == "" && empty != 0 && len(repeats) == 0 {
		var err error
		proof, err = s.stagedReplacement(ctx, now, h, empty)
		if err != nil {
			return none, nil, err
		}
		staged = proof != ""
	}
	if proof == "" {
		var err error
		proof, err = s.leafProof(ctx, now, h)
		if err != nil {
			return none, nil, err
		}
	}
	if proof == "" && len(repeats) == 0 {
		var err error
		proof, err = s.nodeRetirement(ctx, now, h)
		if err != nil && !isolated(err) {
			return none, nil, err
		}
	}
	if proof == "" {
		return none, nil, nil
	}
	last := h[3]
	r, e := d.extent(last.body)
	if e != nil || r.unwritten || r.logical != 0 || uint64(r.length) != last.forkBlocks || r.length != (last.size-1)/d.block+1 {
		return none, nil, nil
	}
	runs, e := d.mapping(ctx, last, true)
	if e != nil && !isolated(e) {
		return none, nil, e
	}
	if e != nil || len(runs) != 1 || runs[0].State != f.Data || runs[0].Length != last.size {
		return none, nil, nil
	}
	area := f.Span{Offset: r.physical * d.block, Length: r.length * d.block}
	// The usage index clips its answers to the query. Every linked
	// version and the unlink must claim this full physical interval once.
	expected := make(map[uint64]bool, len(h)-2)
	for _, v := range h[2:] {
		expected[v.lsn] = true
	}
	identity := owner(last)
	e = s.usage.Visit(ctx, d.m.View.Descriptor(), area, func(_ int, v u.Observation) error {
		if !v.Confirmed || v.At.Timeline != "xlog" || v.Kind != u.Claimed || v.Owner != identity || v.Span != area || !expected[v.At.Order] {
			return f.ErrGap
		}
		delete(expected, v.At.Order)
		return nil
	})
	if e != nil && !isolated(e) {
		return none, nil, e
	}
	if e != nil || len(expected) > 0 {
		return none, nil, nil
	}
	a, e := s.splitTimeline(ctx)
	if e != nil || a == nil {
		return none, nil, e
	}
	first := h[len(h)-1].lsn
	if empty != 0 {
		firstLinked := h[len(h)-1]
		if firstLinked.links != 1 || firstLinked.coreOnly || !d.reflink || d.agblocks <= 0 || len(bytes.TrimRight(now.body, "\x00")) != 0 {
			return none, nil, nil
		}
		ag := r.physical / d.agblocks
		earliest := a.earliest[ag]
		// A delayed allocation is eligible only with its own complete
		// transition. The earliest-occupied alternative cannot prove it.
		if earliest == 0 || earliest > first || staged && earliest >= first {
			return none, nil, nil
		}
		// A preceding free-tree image must show the entire new allocation.
		// Without an earlier image, only claim occupancy at the first
		// complete image. Require independent directory observations,
		// the matching unlinked mapping and a later free transition.
		if earliest < first {
			if e = a.assigned(ctx, d, area, empty, first); e != nil {
				if !isolated(e) {
					return none, nil, e
				}
				return none, nil, nil
			}
			proof += fmt.Sprintf(", empty inode %016x then full allocation %016x", empty, first)
		} else {
			proof += fmt.Sprintf(", empty inode %016x then earliest occupied image %016x, allocation time unknown", empty, first)
		}
	}
	steps := []uint64{h[1].lsn}
	for i := len(repeats) - 1; i >= 0; i-- {
		steps = append(steps, repeats[i].lsn)
		proof += fmt.Sprintf(", empty unlinked fork again at %016x", repeats[i].lsn)
	}
	steps = append(steps, h[0].lsn)
	for _, at := range steps {
		if e = a.freed(ctx, d, area, first, at, true); e == nil {
			return last, &f.Finding{Check: "XFS linked versions", Result: "corroborated", Reason: fmt.Sprintf("%d records with identical extent from %016x through final unlink %016x, cleared at %016x, released at %016x, %s", len(h)-2, first, h[2].lsn, h[1].lsn, at, proof)}, nil
		}
		if !isolated(e) {
			return none, nil, e
		}
	}
	return none, nil, nil
}

// An inode log item still addresses a 16 KiB cluster. A whole
// 64-inode creation covers two clusters and can start on either
// 16 KiB boundary on this non-sparse filesystem.
func (g *geometry) narrowCluster() bool {
	return g.block == 1024 && g.sector == 512 && g.inodeSize == 512 && g.inopb == 2 &&
		g.inoalign == 16 && g.agblocks > 0 && g.agblocks%16 == 0 && g.reflink && !g.rmap && !g.sparse
}

func (d *disk) narrowAlias() bool { return d.aliasRelease && d.narrowCluster() }

// Keep the earliest empty unlinked image for the link transition.
// Later empty images may record metadata-only updates before retirement.
// Validate every one and keep its LSN as a possible release transaction.
// Do not change the scanner's history or skip any positive-length version.
func aliasClears(now inode, h []inode) ([]inode, []inode) {
	// Up to three extra clears may accompany a terminal record, one
	// required clear and two to ten earlier records. aliasChain checks all
	// remaining nonempty versions before any evidence is accepted.
	if len(h) < 5 || len(h) > 15 {
		return h, nil
	}
	i := 1
	for ; i < len(h) && h[i].size == 0; i++ {
		v := h[i]
		if v.number != now.number || v.birth != now.birth || v.gen == 0 || v.gen+1 != now.gen ||
			v.lsn == 0 || v.lsn >= h[i-1].lsn || v.links != 0 || v.mode != regular || v.format != extents ||
			!v.releaseMapped || v.realtime || v.coreOnly || v.count != 0 || v.forkBlocks != 0 ||
			v.attributeCount != 0 || v.attr != nil || len(v.body) != 0 {
			return h, nil
		}
	}
	if i < 3 || i > 5 || len(h)-i < 2 || len(h)-i > 10 {
		return h, nil
	}
	normalized := make([]inode, 1, 2+len(h)-i)
	normalized[0] = h[0]
	return append(normalized, h[i-1:]...), h[1 : i-1]
}
