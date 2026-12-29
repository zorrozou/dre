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

// Legacy single-indirect blocks have no inode identity or checksum of
// their own. Do not relax the same-transaction check in priorTree. Look
// for an earlier, byte-identical linked inode committed with that page.
func (o *closedOrphan) earlierIndirect(ctx context.Context, d *disk, h *history, live inode, ch change) (inode, change, f.Finding, error) {
	fail := func(err error) (inode, change, f.Finding, error) { return inode{}, change{}, f.Finding{}, err }
	if live.flags&(inlineFlag|extentFlag|encryptedFlag|eaInodeFlag|0x40000|0x4) != 0 || live.size <= 12*d.block || live.size > (12+d.block/4)*d.block ||
		u32(live.bytes, 92) != 0 || u32(live.bytes, 96) != 0 || u32(live.bytes, 104) != 0 || u16(live.bytes, 118) != 0 {
		return fail(f.ErrGap)
	}
	no := uint64(u32(live.bytes, 88))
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
	block, _, err := h.read(ctx, rec.Value, d.block)
	if err != nil {
		return fail(err)
	}
	groups, err := d.singleIndirectBlocks(prior, block)
	if err != nil {
		return fail(err)
	}
	ordered := slices.Sorted(maps.Keys(groups))
	for i := rank; i >= o.release; i-- {
		p := closeProof{d, h, i, o}
		if i > ch.order {
			if err = p.allocated(ctx, live.num, true, false); err != nil {
				return fail(err)
			}
		}
		for _, id := range ordered {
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
	proof := f.Finding{Check: "indirect ownership", Result: "matched", Reason: fmt.Sprintf("identical linked inode and single indirect block %d committed together in transaction %d, unchanged inode through transaction %d, allocation verified to release %d", no, tx[rank].Sequence, tx[ch.order].Sequence, tx[o.release].Sequence)}
	return prior, witness, proof, nil
}

// Account for the indirect block itself, the direct references and all
// referenced entries, without treating capacity beyond EOF as file data.
func (d *disk) singleIndirectBlocks(in inode, page []byte) (map[int64][]int64, error) {
	if int64(len(page)) != d.block || d.block < 1024 || d.bpg <= 0 || len(in.bytes) < 120 || in.size <= 12*d.block || in.size > (12+d.block/4)*d.block {
		return nil, f.ErrCorrupt
	}
	n := (in.size-1)/d.block + 1
	groups := map[int64][]int64{}
	seen := map[int64]bool{}
	add := func(b int64) bool {
		if b <= 0 || b >= d.blocks || seen[b] || d.metadataBlock(b) {
			return false
		}
		seen[b] = true
		g, i := (b-d.first)/d.bpg, (b-d.first)%d.bpg
		groups[g] = append(groups[g], i)
		return true
	}
	if !add(int64(u32(in.bytes, 88))) {
		return nil, f.ErrCorrupt
	}
	for i := 0; i < 12; i++ {
		b := int64(u32(in.bytes, 40+4*i))
		if b != 0 && !add(b) {
			return nil, f.ErrCorrupt
		}
	}
	for at := 0; at < len(page); at += 4 {
		b := int64(u32(page, at))
		if b != 0 && (int64(at/4)+12 >= n || !add(b)) {
			return nil, f.ErrCorrupt
		}
	}
	sectors := int64(u32(in.bytes, 28)) + int64(u16(in.bytes, 116))<<32
	if int64(len(seen))*(d.block/512) != sectors {
		return nil, f.ErrCorrupt
	}
	return groups, nil
}
