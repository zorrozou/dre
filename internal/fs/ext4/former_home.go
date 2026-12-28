package ext4

import (
	"bytes"
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// For a verified initialized replacement with a missing final old
// commit, only checksummed home locations are candidate sources.
// Uncommitted tags can veto those locations, never replace them.
func (o *formerVolume) homeOrphans(ctx context.Context, d *disk, sb []byte, log []f.Run, v f.View, list *f.ObjectList) error {
	if !o.home || o.checkpoint || o.initial == nil || o.target != nil || o.unmount || o.current.Spec().Name != "ext4" {
		return f.ErrCorrupt
	}
	if e := d.reserveOrphanLog(sb, log); e != nil {
		return e
	}
	tail, e := jbd2.CheckUncommitted(ctx, v, sb[104:120], d.block, uint64(d.blocks))
	if e != nil {
		return fmt.Errorf("uncommitted tail not established: %w", e)
	}
	byTarget := make(map[uint64]jbd2.Reference)
	for _, r := range tail.Blocks {
		byTarget[r.Target] = r
	}
	h := history{view: v, mapping: log}
	// Recheck the complete physical page against the new allocation.
	// A three-byte inode slice cannot clear a partly occupied table page.
	checked := make(map[int64]bool)
	var veto error
	compare := func(ctx context.Context, b int64) ([]byte, int64, error) {
		if e := ctx.Err(); e != nil {
			return nil, 0, e
		}
		if veto != nil {
			return nil, 0, veto
		}
		if !checked[b] {
			if len(checked) >= 1<<16 {
				return nil, 0, f.ErrBudget
			}
			span := f.Span{Offset: b * d.block, Length: d.block}
			ref := u.PriorFile{Key: f.Key{Volume: o.prior, Object: "home-metadata"}, Size: d.block, Extents: []u.PriorExtent{{Span: f.Span{Length: d.block}, Physical: span.Offset}}}
			ok, err := o.initial.CheckFree(ctx, o.vol, u.Query{Member: o.m.ID, Span: span}, ref, 1<<16)
			if err != nil {
				return nil, 0, err
			}
			if !ok {
				veto = fmt.Errorf("%w: previous home metadata block %d is not wholly free", f.ErrCorrupt, b)
				return nil, 0, veto
			}
		}
		raw, err := d.read(ctx, b*d.block, d.block)
		if err != nil {
			return nil, 0, err
		}
		if r, ok := byTarget[uint64(b)]; ok && !checked[b] {
			other, _, err := h.read(ctx, r, d.block)
			if err != nil {
				return nil, 0, err
			}
			if !bytes.Equal(raw, other) {
				veto = fmt.Errorf("%w: uncommitted log block %d contradicts home metadata block %d", f.ErrCorrupt, r.LogBlock, b)
				return nil, 0, veto
			}
		}
		checked[b] = true
		return raw, b * d.block, nil
	}
	proof := f.Finding{Check: "uncommitted tail", Result: "veto only", Reason: fmt.Sprintf("sequence %d, descriptor %d, empty commit slot %d before head %d, %d adjacent prior commits, metadata and payload only from original locations", tail.Sequence, tail.Descriptor, tail.EmptySlot, tail.Head, tail.Earlier)}
	w := &orphanWalk{d: d, readPage: compare, homeLists: map[int64]bool{}}
	if err := o.orphanFiles(ctx, w, list); err != nil {
		return err
	}
	if veto != nil {
		return veto
	}
	i := int64(d.orphanFile) - 1
	listTable := d.groupsData[i/d.ipg].table + (i%d.ipg)*d.inodeSize/d.block
	var tables, lists int
	for _, r := range tail.Blocks {
		n := int64(r.Target)
		if !checked[n] {
			continue
		}
		if n == listTable {
			tables++
		}
		if w.homeLists[n] {
			lists++
		}
	}
	if lists < 1 || tables < 1 {
		return fmt.Errorf("%w: no common inode and list witnesses in the final descriptor", f.ErrCorrupt)
	}
	proof.Reason += fmt.Sprintf(", %d home metadata blocks checked", len(checked))
	list.Issues = append(list.Issues, proof)
	for i := range list.Objects {
		obj := &list.Objects[i]
		obj.Key.Snapshot = "prior-orphan-home"
		obj.Evidence = append(obj.Evidence, proof)
	}
	return nil
}
