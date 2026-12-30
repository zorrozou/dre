package ext4

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A linked, truncated file is absent from a normal tombstone scan.
// Append earlier versions after the inode walk with their own cursors.
// For the explicit empty-only method never visit file payloads.
func (r *replayState) transitions(ctx context.Context, s *scanner, empty bool) (f.Scanner, error) {
	d, h := s.d, r.h
	if e := h.buildPages(ctx, d.id); e != nil {
		return nil, e
	}
	reader := &formerFiles{d: d, h: h}
	list := &f.ObjectList{}
	groupAt := make(map[int64]int64)
	for i, g := range d.groupsData {
		groupAt[g.table] = int64(i)
	}
	width := (d.ipg*d.inodeSize + d.block - 1) / d.block
	seen := make(map[uint64]bool)
	for order, tx := range h.index.Transactions[:r.log.Pending] {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		for _, ref := range tx.Blocks {
			if seen[ref.Target] || h.blocked(ref.Target, order) {
				continue
			}
			seen[ref.Target] = true
			b := int64(ref.Target)
			i := sort.Search(len(d.tables), func(i int) bool { return d.tables[i] > b }) - 1
			if i < 0 || b-d.tables[i] >= width {
				continue
			}
			if e := s.zeroPage(ctx, reader, list, groupAt[d.tables[i]], b, order, r.log.Pending, empty); e != nil && !isolated(e) {
				return nil, e
			}
		}
	}
	if empty {
		return list, nil
	}
	if len(list.Objects) == 0 {
		return s, nil
	}
	end := uint64(d.inodes)
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if cursor >= end {
			b, e := list.Next(ctx, cursor-end, limit)
			b.Next += end
			return b, e
		}
		b, e := s.Next(ctx, cursor, limit)
		if e == nil && b.Done {
			if b.Next != end {
				return f.Batch{}, f.ErrCorrupt
			}
			b.Done = false
		}
		return b, e
	}), nil
}

func (s *scanner) zeroPage(ctx context.Context, read *formerFiles, list *f.ObjectList, gi, b int64, order, pending int, empty bool) error {
	d, h := s.d, s.history
	rank := h.stamp(order).Order
	if rank <= 1 {
		return nil
	}
	page, _, last, e := read.page(ctx, uint64(b), rank)
	if e != nil {
		return e
	}
	if last.Order != rank {
		return f.ErrCorrupt
	}
	state := zeroHistory{block: b, group: gi, after: page, order: order}
	state.allocated, e = read.bitmap(ctx, gi, rank, false)
	if e != nil {
		return e
	}
	// Only a pinned view may extend the search beyond the last table
	// write. Earlier slots must never introduce an unjournaled home run.
	if h.pinned && d.metadata && order+1 < pending {
		state.follow = make([]bool, d.block/d.inodeSize)
	}
	for rank > 1 {
		prev, base, prior, e := read.page(ctx, uint64(b), rank-1)
		if e != nil {
			return e
		}
		if prior.Order == 0 || prior.Order >= rank {
			return f.ErrCorrupt
		}
		before, e := read.bitmap(ctx, gi, prior.Order, false)
		if e != nil {
			return e
		}
		if e = s.zeroPair(ctx, read, list, &state, prev, base, prior, before, empty); e != nil {
			return e
		}
		next := len(h.index.Transactions) - int(prior.Order)
		if next >= pending || h.blocked(uint64(b), next) || !slices.Contains(state.follow, true) {
			break
		}
		rank = prior.Order
		state.after, state.allocated = prev, before
		state.order = next
		state.skipped++
	}
	return nil
}

// follow holds only the slots whose complete bytes and allocation have
// remained unchanged through every subsequent write to this table block.
// A differing slot is retired even if it matches again further back.
type zeroHistory struct {
	block, group     int64
	after, allocated []byte
	order, skipped   int
	follow           []bool
}

func (s *scanner) zeroPair(ctx context.Context, read *formerFiles, list *f.ObjectList, state *zeroHistory, prev []byte, base int64, prior pageRecord, before []byte, empty bool) error {
	d, h := s.d, s.history
	b, gi, order := state.block, state.group, state.order
	page, after := state.after, state.allocated
	offset := (b - d.groupsData[gi].table) * d.block / d.inodeSize
	for j := int64(0); j < d.block/d.inodeSize; j++ {
		if state.skipped > 0 && !state.follow[j] {
			continue
		}
		if state.follow != nil {
			state.follow[j] = false
		}
		idx := offset + j
		n := gi*d.ipg + idx + 1
		if idx >= d.ipg || n > d.inodes {
			break
		}
		if n < d.firstInode || n == int64(d.orphanFile) || slices.Contains(d.reserved, uint32(n)) {
			continue
		}
		mask := byte(1) << uint(idx%8)
		inUse := after[idx/8]&mask != 0
		if !inUse && !empty {
			continue
		}
		off := j * d.inodeSize
		now, e := d.decodeInode(n, b*d.block+off, page[off:off+d.inodeSize])
		if e != nil || now.kind != modeFile || now.size != 0 || now.flags&(encryptedFlag|eaInodeFlag|4) != 0 {
			continue
		}
		same := bytes.Equal(page[off:off+d.inodeSize], prev[off:off+d.inodeSize])
		occupied := before[idx/8]&mask != 0
		if same {
			if state.follow != nil && occupied == inUse {
				state.follow[j] = true
			}
			continue
		}
		if !occupied {
			continue
		}
		used, e := d.allocation(ctx, gi, idx, true)
		if e != nil {
			return e
		}
		if used != inUse {
			continue
		}
		old, e := d.decodeInode(n, base+off, prev[off:off+d.inodeSize])
		if e != nil || old.kind != modeFile || old.links == 0 || old.dtime != 0 || old.flags&(encryptedFlag|eaInodeFlag|4) != 0 || !identity(old).matches(now) {
			continue
		}
		event := "truncated"
		switch {
		case inUse && old.size > 0 && now.dtime == 0 && now.links == old.links:
		case !inUse && old.size == 0 && now.dtime != 0 && now.links == 0 && empty:
			event = "empty unlink"
		default:
			continue
		}
		tx := h.index.Transactions[order]
		proof := f.Finding{Check: "committed length change", Result: event, Reason: fmt.Sprintf("inode %d generation %d size %d to zero in transaction %d, previous occupied slot and current allocation verified", n, old.gen, old.size, tx.Sequence)}
		obj := f.Object{Key: f.Key{Volume: d.id, Object: strconv.FormatInt(n, 10), Generation: strconv.FormatUint(uint64(old.gen), 10), Snapshot: fmt.Sprintf("zero-%08x", tx.Sequence)}, Status: f.Historical, Evidence: []f.Finding{proof}}
		stable, err := s.stableAllocation(ctx, h, gi, idx, order, inUse)
		if err != nil {
			return err
		}
		if !stable {
			if empty {
				if len(list.Issues) < 128 {
					list.Issues = append(list.Issues, allocationIssue(n))
				}
			} else if len(s.issues) < 96 {
				s.issues = append(s.issues, allocationIssue(n))
			}
			continue
		}
		if state.skipped > 0 {
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "committed slot continuity", Result: "matched", Reason: fmt.Sprintf("same inode slot in %d later committed table writes, subsequent inode allocation verified", state.skipped)})
		}
		if empty {
			obj.Links, e = s.oldLinks(ctx, h, now, len(h.index.Transactions)-int(prior.Order))
			if e != nil {
				return e
			}
		} else {
			ch := change{ref: prior.Value, order: len(h.index.Transactions) - int(prior.Order)}
			ok, e := s.restoreVersion(ctx, h, now, old, ch, order, &obj, event)
			if e != nil {
				if isolated(e) {
					continue
				}
				return e
			}
			if !ok {
				continue
			}
		}
		if len(list.Objects) >= 4096 {
			return f.ErrBudget
		}
		list.Objects = append(list.Objects, obj)
	}
	return nil
}
