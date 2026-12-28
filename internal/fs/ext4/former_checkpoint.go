package ext4

import (
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// An orphan entry belongs to the generation witnessed by the same
// transaction. Never backfill a missing table, list or index page from
// another commit or from the reformatted home locations.
type orphanCheckpoint struct {
	h                       *history
	sequence, start, commit uint32
	refs                    map[uint64]jbd2.Reference
	checked                 map[int64]bool
}

func (o *formerVolume) committedOrphans(ctx context.Context, d *disk, sb []byte, h *history, list *f.ObjectList) error {
	if o.unmount || !o.checkpoint || h == nil || len(h.index.Transactions) == 0 || h.index.Head == 0 || h.index.Barrier != "" || h.index.Rejected != 0 {
		return f.ErrCorrupt
	}
	if e := d.reserveOrphanLog(sb, h.mapping); e != nil {
		return e
	}
	latest := h.index.Transactions[0]
	t := &orphanCheckpoint{h: h, sequence: latest.Sequence, start: latest.Start, commit: latest.Commit, refs: make(map[uint64]jbd2.Reference), checked: make(map[int64]bool)}
	for _, r := range latest.Blocks {
		if e := ctx.Err(); e != nil {
			return e
		}
		if _, dup := t.refs[r.Target]; dup || r.Target >= uint64(d.blocks) || r.LogBlock == 0 {
			return f.ErrCorrupt
		}
		t.refs[r.Target] = r
	}
	for _, b := range latest.Revoked {
		if _, found := t.refs[b]; found {
			return f.ErrCorrupt
		}
	}
	read := func(ctx context.Context, b int64) ([]byte, int64, error) {
		r, ok := t.refs[uint64(b)]
		if !ok {
			return nil, 0, fmt.Errorf("%w: block %d absent from last commit %d", f.ErrGap, b, t.sequence)
		}
		return h.read(ctx, r, d.block)
	}
	return o.orphanFiles(ctx, &orphanWalk{d: d, tx: t, readPage: read}, list)
}

func (t *orphanCheckpoint) checkGroup(ctx context.Context, d *disk, g int64) error {
	if g < 0 || g >= d.groups {
		return f.ErrRange
	}
	if t.checked[g] {
		return nil
	}
	start := d.first + 1 + g*d.descSize/d.block
	ref, ok := t.refs[uint64(start)]
	if !ok {
		return fmt.Errorf("%w: last commit does not include group %d descriptor", f.ErrGap, g)
	}
	b, _, e := t.h.read(ctx, ref, d.block)
	if e != nil {
		return e
	}
	offset := g * d.descSize % d.block
	if int64(len(b)) != d.block || offset > d.block-d.descSize {
		return f.ErrCorrupt
	}
	row, checked := d.descriptor(g, b[offset:offset+d.descSize])
	if !checked || row.invalid || row.flags&1 != 0 || !sameLocations(row, d.groupsData[g]) {
		return fmt.Errorf("%w: committed group %d descriptor conflicts with backups", f.ErrCorrupt, g)
	}
	t.checked[g] = true
	return nil
}
func (t *orphanCheckpoint) proof(w *orphanWalk, n int) f.Finding {
	d := w.d
	g := (int64(d.orphanFile) - 1) / d.ipg
	ix := d.first + 1 + g*d.descSize/d.block
	return f.Finding{Check: "prior orphan transaction", Result: "corroborated", Reason: fmt.Sprintf("latest transaction %d, start %d, commit %d, next %d, group %d descriptor log %d, list inode %d, %d of %d list pages in this transaction, %d entries, no claim for absent pages", t.sequence, t.start, t.commit, t.h.index.Head, g, t.refs[uint64(ix)].LogBlock, d.orphanFile, w.seenPages, w.listCount, n)}
}
func (t *orphanCheckpoint) where(d *disk, in inode) f.Finding {
	i := int64(in.num) - 1
	g := i / d.ipg
	gd := d.first + 1 + g*d.descSize/d.block
	table := d.groupsData[g].table + (i%d.ipg)*d.inodeSize/d.block
	return f.Finding{Check: "prior inode transaction", Result: "same commit", Reason: fmt.Sprintf("sequence %d, group %d descriptor log %d, inode table block %d log %d, record offset %d", t.sequence, g, t.refs[uint64(gd)].LogBlock, table, t.refs[uint64(table)].LogBlock, in.loc)}
}

func (o *formerVolume) orphanDigest(ctx context.Context, obj *f.Object) error {
	if !o.checkpoint || o.target == nil || !o.target.File.Matches(*obj) {
		return f.ErrRange
	}
	x := extentSearch{vol: o.vol, want: o.target.File}
	// A current allocation does not prove a write. The only exception to
	// masking those bytes is a separate grant for the one exact digest.
	matched, e := x.try(ctx, obj, obj.Runs, "committed orphan mapping at original addresses", false)
	if e != nil {
		return e
	}
	if !matched {
		obj.Unresolved = "no matching complete digest at confirmed prior positions"
		obj.Runs = []f.Run{{Span: f.Span{Length: obj.Size}, State: f.Missing, Reason: obj.Unresolved}}
		obj.Evidence = append(obj.Evidence, x.finding("unavailable", obj.Unresolved))
	}
	return nil
}
