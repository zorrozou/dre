package ext4

import (
	"bytes"
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Revocation is a barrier to journal replay. Never use a revoked
// metadata page. A separate single-block data match can be offered
// only with an independent whole-file digest, even for partial requests.
// No old directory evidence participates in this path.
func (s *scanner) revokedMatch(ctx context.Context, h *history, now, old inode, ch change, deletedOrder int, runs []f.Run, obj *f.Object) (bool, error) {
	d := s.d
	if d == nil || h == nil || d.block <= 0 || d.inodeSize <= 0 || !d.metadata || d.journalInode == 0 || d.tablesBackup != nil || d.orphanPresent || d.lastOrphan != 0 ||
		now.loc < 0 || now.loc%d.block > d.block-d.inodeSize || h.problem != "" || h.external != "" || h.usage == nil || d.bpg <= 0 || d.ipg <= 0 || len(runs) != 1 ||
		ch.order <= 1 || ch.order >= maxCloseWindow || ch.order >= len(h.index.Transactions) || deletedOrder != ch.order-1 ||
		old.links != 1 || old.dtime != 0 || old.gen == 0 || !now.deleted || now.links != 0 || now.size != 0 || now.dtime == 0 ||
		!editCore(now) || !editCore(old) || !sameEditIdentity(old, now) || u16(now.bytes, 42) != 0 || u32(now.bytes, 28) != 0 ||
		!bytes.Equal(now.bytes[52:64], make([]byte, 12)) {
		return false, nil
	}
	start, n, ok := editSpan(old, d.block)
	r := runs[0]
	if !ok || n != 1 || start < d.first || start >= d.blocks || d.metadataBlock(start) || r.State != f.Data || r.Offset != 0 ||
		r.Physical != start*d.block || r.Length != old.size || r.Member != d.member.ID || len(h.byBlock[uint64(start)]) != 0 {
		return false, nil
	}
	revoke, ok := h.revoked[uint64(start)]
	if !ok || revoke < 0 || revoke >= deletedOrder {
		return false, nil
	}
	// Keep descriptor, inode, and block bitmaps on the same committed
	// timeline. Require a real release in the deletion transaction and no
	// subsequent reallocation or ambiguous revoke.
	if e := h.buildPages(ctx, d.id); e != nil {
		return false, e
	}
	owner := new(closedOrphan)
	group, index := (start-d.first)/d.bpg, (start-d.first)%d.bpg
	seen := 0
	observations := 0
	for order := ch.order; order >= 0; order-- {
		if e := ctx.Err(); e != nil {
			return false, e
		}
		p := closeProof{d, h, order, owner}
		for _, b := range h.index.Transactions[order].Revoked {
			observations++
			if observations > maxCloseReads {
				return false, nil
			}
			if b == uint64(start) {
				seen++
			}
		}
		want, exact := order == ch.order, order == deletedOrder
		// Every retained copy after deletion must still describe the
		// terminal slot on disk. Do not infer continuity across a missing
		// or revoked inode-table page.
		if !want {
			slot, e := p.page(ctx, now.loc/d.block, exact)
			if e != nil {
				if isolated(e) {
					return false, nil
				}
				return false, e
			}
			off := now.loc % d.block
			if off+d.inodeSize > int64(len(slot)) || !bytes.Equal(slot[off:off+d.inodeSize], now.bytes) {
				return false, nil
			}
		}
		if e := p.allocated(ctx, old.num, want, exact); e != nil {
			if isolated(e) {
				return false, nil
			}
			return false, e
		}
		mask, e := p.allocationPage(ctx, group, false, exact)
		if e != nil {
			if isolated(e) {
				return false, nil
			}
			return false, e
		}
		if index/8 >= int64(len(mask)) || (mask[index/8]&(1<<uint(index%8)) != 0) != want {
			return false, nil
		}
	}
	if seen != 1 {
		return false, nil
	}
	checked, blocked, e := h.usage.RestrictDeleted(ctx, d.member, h.stamp(deletedOrder), "", runs)
	if e != nil {
		return false, e
	}
	if blocked != 0 || len(checked) != 1 || checked[0].State != f.Data || checked[0].Length != old.size || checked[0].Physical != r.Physical {
		return false, nil
	}
	obj.Key.Snapshot = fmt.Sprintf("jbd2-%08x", h.index.Transactions[ch.order].Sequence)
	obj.Status = f.Historical
	obj.Size = old.size
	obj.Runs = checked
	obj.Links = nil
	obj.RequireDigest = true
	obj.Evidence = append(obj.Evidence, f.Finding{Check: "revoked data match", Result: "conditional", Reason: fmt.Sprintf("single data block %d released in transaction %d, separate later revoke, original bytes and name unproven, full expected digest required", start, h.index.Transactions[deletedOrder].Sequence)})
	return true, nil
}
