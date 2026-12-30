package ext4

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	versions "github.com/zorrozou/dre/pkg/history"
)

// A file may still be allocated after the last unlink. The timestamp of
// the final deletion cannot be used to identify intervening orphan slots.
// Limit extra historical work per proof. The outcome cannot depend on where a job resumed.
const maxCloseWindow = 64
const maxCloseReads = 1 << 14

type closedOrphan struct {
	blockSize               int64
	reads                   int
	leafRuns, indexPages    int
	revisions               []openRevision
	edits                   int
	last                    inode
	latest, unlink, release int // transaction ranks, newest first
}

func sameUnlinkedFile(a, b inode) bool {
	// Birth time, generation and checksummed inode identity have already
	// been checked by restore. Reject metadata changes that could select a
	// different byte range or a different representation.
	if a.num != b.num || a.gen != b.gen || a.size != b.size || a.flags != b.flags || a.kind != modeFile || b.kind != modeFile ||
		len(a.bytes) != len(b.bytes) || len(a.bytes) < 160 || u16(a.bytes, 128) < 24 || int(u16(a.bytes, 128)) > len(a.bytes)-128 || u16(a.bytes, 128) != u16(b.bytes, 128) ||
		a.flags&(encryptedFlag|eaInodeFlag|0x4) != 0 || a.flags&(extentFlag|inlineFlag) == extentFlag|inlineFlag {
		return false
	}
	if u32(a.bytes, 28) != u32(b.bytes, 28) || u16(a.bytes, 116) != u16(b.bytes, 116) ||
		u32(a.bytes, 16) != u32(b.bytes, 16) || u32(a.bytes, 136) != u32(b.bytes, 136) ||
		!bytes.Equal(a.bytes[40:100], b.bytes[40:100]) || !bytes.Equal(a.bytes[144:152], b.bytes[144:152]) {
		return false
	}
	return a.flags&inlineFlag == 0 || bytes.Equal(a.bytes[160:], b.bytes[160:])
}

type closeProof struct {
	d     *disk
	h     *history
	order int
	owner *closedOrphan
}

// Only a committed image at this rank or earlier may answer. No current
// bitmap, table record or list page is a substitute for missing history.
func (p closeProof) page(ctx context.Context, no int64, exact bool) ([]byte, error) {
	d, h := p.d, p.h
	if no < 0 || no >= d.blocks || p.owner.reads >= maxCloseReads {
		return nil, f.ErrGap
	}
	p.owner.reads++
	stamp := versions.Stamp{Timeline: h.timeline, Order: h.stamp(p.order).Order}
	rec, e := h.pages.At(ctx, uint64(no), stamp)
	if e != nil {
		return nil, e
	}
	if rec.State != versions.Present || exact && rec.Order != stamp.Order || h.blocked(uint64(no), len(h.index.Transactions)-int(rec.Order)) {
		return nil, f.ErrGap
	}
	v, _, e := h.read(ctx, rec.Value, d.block)
	return v, e
}

func (p closeProof) allocated(ctx context.Context, n uint32, want, exact bool) error {
	d := p.d
	if int64(n) < d.firstInode || int64(n) > d.inodes || d.systemInode(n) {
		return f.ErrCorrupt
	}
	group, index := (int64(n)-1)/d.ipg, (int64(n)-1)%d.ipg
	bits, e := p.allocationPage(ctx, group, true, exact)
	if e != nil {
		return e
	}
	if (bits[index/8]&(1<<uint(index%8)) != 0) != want {
		return f.ErrCorrupt
	}
	return nil
}

func (p closeProof) allocationPage(ctx context.Context, group int64, ino, exact bool) ([]byte, error) {
	d := p.d
	if group < 0 || group >= d.groups {
		return nil, f.ErrCorrupt
	}
	pos := group * d.descSize
	head, e := p.page(ctx, d.first+1+pos/d.block, false)
	if e != nil {
		return nil, e
	}
	offset := pos % d.block
	if offset+d.descSize > int64(len(head)) {
		return nil, f.ErrCorrupt
	}
	g, ok := d.descriptor(group, head[offset:offset+d.descSize])
	curr := d.groupsData[group]
	if !ok || curr.invalid || g.invalid || g.table != curr.table || g.inodeMap != curr.inodeMap || g.blockMap != curr.blockMap {
		return nil, f.ErrCorrupt
	}
	target, size, checksum, flag := g.blockMap, d.bpg, g.blockCRC, uint16(2)
	if ino {
		target, size, checksum, flag = g.inodeMap, d.ipg, g.inodeCRC, 1
	}
	if g.flags&flag != 0 || size <= 0 || size%8 != 0 || size > d.block*8 {
		return nil, f.ErrCorrupt
	}
	bits, e := p.page(ctx, target, exact)
	if e != nil {
		return nil, e
	}
	sum := rawCRC(d.seed, bits[:size/8])
	if d.descSize < 64 {
		sum &= 0xffff
	}
	if sum != checksum {
		return nil, f.ErrCorrupt
	}
	return bits[:size/8], nil
}

// For the traditional representation the head and each i_dtime form a
// linked list. A head observed today cannot prove membership at unlink.
func (p closeProof) chain(ctx context.Context, o *closedOrphan) error {
	d := p.d
	at, e := p.page(ctx, d.first, p.order == o.unlink || p.order == o.release)
	if e != nil {
		return e
	}
	start := int64(1024) % d.block
	sb := at[start : start+1024]
	if !checkedSuper(sb) || hex.EncodeToString(sb[104:120]) != d.id || u32(sb, 92)&0x1000 != 0 ||
		1024<<u32(sb, 24) != d.block || u32(sb, 40) != uint32(d.ipg) {
		return f.ErrCorrupt
	}
	head := u32(sb, 0xe8)
	if p.order == o.unlink && head != o.last.num || p.order == o.release && head != 0 {
		return f.ErrCorrupt
	}
	seen := map[uint32]bool{}
	for n := head; n != 0; {
		if len(seen) >= maxCloseWindow || seen[n] {
			return f.ErrCorrupt
		}
		seen[n] = true
		if e = p.allocated(ctx, n, true, false); e != nil {
			return e
		}
		g, i := (int64(n)-1)/d.ipg, (int64(n)-1)%d.ipg
		off := d.groupsData[g].table*d.block + i*d.inodeSize
		page, e := p.page(ctx, off/d.block, false)
		if e != nil {
			return e
		}
		loc := off % d.block
		if loc+d.inodeSize > d.block {
			return f.ErrCorrupt
		}
		in, e := d.decodeInode(int64(n), off, page[loc:loc+d.inodeSize])
		if e != nil {
			return e
		}
		if in.kind != modeFile || in.links != 0 || n == o.last.num && (in.dtime != o.last.dtime || !sameUnlinkedFile(o.atOrder(p.order), in)) {
			return f.ErrCorrupt
		}
		n = in.dtime
	}
	if seen[o.last.num] != o.present(p.order) {
		return f.ErrCorrupt
	}
	return nil
}

func (o *closedOrphan) present(order int) bool { return o.release < order && order <= o.unlink }

// Use the checksummed system inode only to enumerate permitted page
// targets. Locating an entry requires a real journal write at unlink and
// another write to the same page at release.
func (o *closedOrphan) file(ctx context.Context, d *disk, h *history) error {
	if o.last.dtime != 0 {
		return f.ErrCorrupt
	}
	in, e := d.inodeAt(ctx, int64(d.orphanFile))
	if e != nil {
		return e
	}
	if in.kind != modeFile || in.links != 1 || in.dtime != 0 || in.flags&inlineFlag != 0 || in.size <= 0 || in.size%d.block != 0 || in.size/d.block > maxOrphanBlocks {
		return f.ErrCorrupt
	}
	runs, e := d.mapping(ctx, in)
	if e != nil {
		return e
	}
	seen := map[int64]bool{}
	var attached, cleared bool
	for _, r := range runs {
		if r.State != f.Data || r.Physical%d.block != 0 || r.Length%d.block != 0 {
			return f.ErrGap
		}
		for step := int64(0); step < r.Length; step += d.block {
			if e = ctx.Err(); e != nil {
				return e
			}
			no := (r.Physical + step) / d.block
			if seen[no] || no <= 0 {
				return f.ErrCorrupt
			}
			seen[no] = true
			changes := h.byBlock[uint64(no)]
			var slot int
			for i := len(changes) - 1; i >= 0; i-- {
				rank := changes[i].order
				if rank > o.unlink {
					continue
				}
				page, err := (closeProof{d, h, rank, o}).page(ctx, no, true)
				if err != nil {
					return err
				}
				if err = d.checkOrphanPage(in, no, page); err != nil {
					return err
				}
				found := 0
				for a := 0; a < len(page)-8; a += 4 {
					if u32(page, a) == o.last.num {
						if found != 0 {
							return f.ErrCorrupt
						}
						found = a + 1
					}
				}
				if rank == o.unlink && found != 0 {
					if attached {
						return f.ErrCorrupt
					}
					attached = true
					slot = found
				}
				if o.present(rank) {
					if found != slot {
						return f.ErrCorrupt
					}
				} else if found != 0 {
					return f.ErrCorrupt
				}
				if rank == o.release && slot != 0 {
					cleared = true
				}
			}
		}
	}
	if !attached || !cleared {
		return f.ErrGap
	}
	return nil
}

func (o *closedOrphan) prove(ctx context.Context, d *disk, h *history, live inode, order int) (f.Finding, error) {
	var proof f.Finding
	if !d.metadata || d.journalInode == 0 || d.tablesBackup != nil || d.orphanPresent || d.lastOrphan != 0 ||
		order-o.release > maxCloseWindow || o.release < 0 || o.release >= o.latest || o.latest > o.unlink || o.unlink >= order ||
		!sameUnlinkedFile(o.atOrder(o.unlink), live) {
		return proof, f.ErrCorrupt
	}
	if e := h.buildPages(ctx, d.id); e != nil {
		return proof, e
	}
	source := "orphan_file"
	if d.orphanFile != 0 {
		if e := o.file(ctx, d, h); e != nil {
			return proof, e
		}
	} else {
		source = "s_last_orphan"
	}
	for rank := order; rank >= o.release; rank-- {
		if e := ctx.Err(); e != nil {
			return proof, e
		}
		p := closeProof{d, h, rank, o}
		if e := p.allocated(ctx, live.num, rank > o.release, rank == o.release); e != nil {
			return proof, e
		}
		if d.orphanFile == 0 {
			if e := p.chain(ctx, o); e != nil {
				return proof, e
			}
		}
	}
	// A long quiet period after release does not disqualify an old file.
	// Check each later bitmap change, without rereading unrelated commits.
	bitmap := d.groupsData[(int64(live.num)-1)/d.ipg].inodeMap
	for _, change := range h.byBlock[uint64(bitmap)] {
		if change.order >= o.release {
			break
		}
		p := closeProof{d, h, change.order, o}
		if e := p.allocated(ctx, live.num, false, true); e != nil {
			return proof, e
		}
	}
	tx := h.index.Transactions
	state := "stable size and mapping"
	if o.edits > 0 && o.last.flags == extentFlag {
		if e := o.verifyOpenBlocks(ctx, d, h, live, order); e != nil {
			return proof, e
		}
		state = fmt.Sprintf("%d observed extent file updates with allocation and release checked", o.edits)
	} else if o.edits > 0 {
		state = fmt.Sprintf("%d verified edits of inline data", o.edits)
	}
	return f.Finding{Check: "orphan release", Result: "matched", Reason: fmt.Sprintf("%s, linked transaction %d, unlinked %d, last unlinked inode record %d, cleared and freed %d, %s, allocation checked across %d commits", source, tx[order].Sequence, tx[o.unlink].Sequence, tx[o.latest].Sequence, tx[o.release].Sequence, state, order-o.release+1)}, nil
}
