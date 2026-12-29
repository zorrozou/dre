package ext4

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	versions "github.com/zorrozou/dre/pkg/history"
)

// Legacy indirect blocks have no inode identity or checksum of
// their own. Do not relax the same-transaction check in priorTree. Look
// for an earlier, byte-identical linked inode committed with every index page.
func (o *closedOrphan) earlierIndirect(ctx context.Context, d *disk, h *history, live inode, ch change) (inode, change, f.Finding, error) {
	fail := func(err error) (inode, change, f.Finding, error) { return inode{}, change{}, f.Finding{}, err }
	if len(live.bytes) < 120 || live.flags&(inlineFlag|extentFlag|encryptedFlag|eaInodeFlag|0x40000|0x4) != 0 ||
		live.size <= 12*d.block || u32(live.bytes, 104) != 0 || u16(live.bytes, 118) != 0 {
		return fail(f.ErrGap)
	}
	// A sparse file can omit the entire single- or double-indirect range.
	var no uint64
	for at := 88; at <= 96 && no == 0; at += 4 {
		no = uint64(u32(live.bytes, at))
	}
	if no == 0 || no >= uint64(d.blocks) || d.metadataBlock(int64(no)) {
		return fail(f.ErrGap)
	}
	// Last committed image immediately before release. A page updated
	// while unlinked, revoked in between, or absent cannot be substituted.
	stamp := versions.Stamp{Timeline: h.timeline, Order: h.stamp(o.release + 1).Order}
	rec, err := h.pages.At(ctx, no, stamp)
	if err != nil {
		return fail(err)
	}
	if rec.State != versions.Present {
		return fail(f.ErrGap)
	}
	rank := len(h.index.Transactions) - int(rec.Order)
	if rank <= ch.order || rank-o.release > maxCloseWindow {
		return fail(f.ErrGap)
	}
	if n, ok := h.revoked[no]; !ok || n != o.release {
		return fail(f.ErrGap)
	}
	target := ch.ref.Target
	offset := live.loc % d.block
	if offset < 0 || offset+d.inodeSize > d.block {
		return fail(f.ErrCorrupt)
	}
	var prior inode
	var witness change
	for _, v := range h.byBlock[target] {
		if v.order <= ch.order {
			continue
		}
		if v.order > rank {
			break
		}
		data, e := (closeProof{d, h, v.order, o}).page(ctx, int64(target), true)
		if e != nil {
			return fail(e)
		}
		slot := data[offset : offset+d.inodeSize]
		if !bytes.Equal(live.bytes, slot) {
			return fail(f.ErrGap)
		}
		if v.order == rank {
			witness = v
			original, base, e := h.read(ctx, v.ref, d.block)
			if e != nil {
				return fail(e)
			}
			if !bytes.Equal(data, original) {
				return fail(f.ErrCorrupt)
			}
			prior, e = d.decodeInode(int64(live.num), base+offset, slot)
			if e != nil {
				return fail(e)
			}
			break
		}
	}
	if witness.order != rank || prior.links == 0 || prior.dtime != 0 {
		return fail(f.ErrGap)
	}
	footprint, err := d.indirectBlocks(ctx, prior, func(block int64) ([]byte, error) {
		if o.reads >= maxCloseReads {
			return nil, f.ErrGap
		}
		o.reads++
		target := uint64(block)
		latest, e := h.pages.At(ctx, target, stamp)
		if e != nil {
			return nil, e
		}
		if latest.State != versions.Present || latest.Order != rec.Order {
			return nil, f.ErrGap
		}
		if r, ok := h.revoked[target]; !ok || r != o.release {
			return nil, f.ErrGap
		}
		if edits := h.byBlock[target]; len(edits) == 0 || edits[0].order != rank {
			return nil, f.ErrGap
		}
		data, _, e := h.read(ctx, latest.Value, d.block)
		return data, e
	})
	if err != nil {
		return fail(err)
	}
	groups := footprint.groups
	ordered := slices.Sorted(maps.Keys(groups))
	for i := rank; i >= o.release; i-- {
		p := closeProof{d, h, i, o}
		if i > ch.order {
			if err = p.allocated(ctx, live.num, true, false); err != nil {
				return fail(err)
			}
		}
		for _, id := range ordered {
			if e := ctx.Err(); e != nil {
				return fail(e)
			}
			ids := groups[id]
			bits, e := p.allocationPage(ctx, id, false, i == o.release)
			if e != nil {
				return fail(e)
			}
			for _, index := range ids {
				if (bits[index/8]&(1<<uint(index%8)) != 0) != (i != o.release) {
					return fail(f.ErrGap)
				}
			}
		}
	}
	tx := h.index.Transactions
	proof := f.Finding{Check: "indirect ownership", Result: "matched", Reason: fmt.Sprintf(
		"identical linked inode and %d indirect pages to depth %d committed together in transaction %d, unchanged inode through transaction %d, allocation verified to release %d",
		footprint.indexes, footprint.depth, tx[rank].Sequence, tx[ch.order].Sequence, tx[o.release].Sequence)}
	return prior, witness, proof, nil
}

// Count data and metadata together. A missing nonzero subtree is never
// a hole. Walk the entire last pointer page so a nonzero reference after
// EOF cannot be silently ignored. Work is bounded by the index byte
// budget, the footprint limit, and at most three indirection levels.
const maxIndirectBlocks = 1 << 18
const maxIndirectBytes = 64 << 20

type indirectFootprint struct {
	disk           *disk
	end            int64
	groups         map[int64][]int64
	seen           map[int64]bool
	indexes, depth int
	read           func(int64) ([]byte, error)
}

func (d *disk) indirectBlocks(ctx context.Context, in inode, read func(int64) ([]byte, error)) (*indirectFootprint, error) {
	if len(in.bytes) < 120 || d.block < 1024 || d.block > 65536 || d.block&(d.block-1) != 0 ||
		d.bpg <= 0 || in.size <= 12*d.block || read == nil {
		return nil, f.ErrCorrupt
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	count := (in.size-1)/d.block + 1
	per := d.block / 4
	if count > 12+per+per*per+per*per*per {
		return nil, f.ErrCorrupt
	}
	sectors := int64(u32(in.bytes, 28)) + int64(u16(in.bytes, 116))<<32
	if sectors == 0 || sectors%(d.block/512) != 0 || sectors/(d.block/512) > maxIndirectBlocks {
		return nil, f.ErrGap
	}
	v := &indirectFootprint{disk: d, end: count, read: read, seen: map[int64]bool{}, groups: map[int64][]int64{}}
	first, span := int64(0), int64(1)
	for i := 0; i < 15; i++ {
		level := max(0, i-11)
		if level > 0 {
			span *= per
		}
		no := int64(u32(in.bytes, 40+4*i))
		if err := v.walk(ctx, no, level, first, span); err != nil {
			return nil, err
		}
		first += span
	}
	if v.indexes == 0 || int64(len(v.seen))*(d.block/512) != sectors {
		return nil, f.ErrCorrupt
	}
	return v, nil
}

func (v *indirectFootprint) walk(ctx context.Context, no int64, level int, first, span int64) error {
	if no == 0 {
		return nil
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	d := v.disk
	if first >= v.end || no < d.first || no >= d.blocks || v.seen[no] || d.metadataBlock(no) {
		return f.ErrCorrupt
	}
	if len(v.seen) >= maxIndirectBlocks {
		return f.ErrGap
	}
	v.seen[no] = true
	g, i := (no-d.first)/d.bpg, (no-d.first)%d.bpg
	v.groups[g] = append(v.groups[g], i)
	if level == 0 {
		return nil
	}
	v.depth = max(v.depth, level)
	v.indexes++
	if int64(v.indexes)*d.block > maxIndirectBytes {
		return f.ErrGap
	}
	page, e := v.read(no)
	if e != nil {
		return e
	}
	if int64(len(page)) != d.block {
		return f.ErrCorrupt
	}
	step := span / (d.block / 4)
	occupied := false
	for off := 0; off < len(page); off += 4 {
		child := int64(u32(page, off))
		if child != 0 {
			occupied = true
			if e = v.walk(ctx, child, level-1, first+int64(off/4)*step, step); e != nil {
				return e
			}
		}
	}
	// An allocated but empty index cannot corroborate a sparse mapping.
	if !occupied {
		return f.ErrGap
	}
	return ctx.Err()
}
