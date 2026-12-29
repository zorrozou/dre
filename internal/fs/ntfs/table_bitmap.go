package ntfs

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// joinTableBitmap uses only the independently mapped table to read links.
// The resulting allocation remains provisional. confirmTable must still
// corroborate every linked slot, all system placements and cluster bits.
func (d *disk) joinTableBitmap(ctx context.Context, chain *tableChain, links tableLinks, table []f.Run, count int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries := links.bitmap
	if count <= 16 || count > 1<<24 || d.cluster <= 0 || d.limit < d.cluster || len(entries) == 0 || len(entries) > maxTableExtensions {
		return f.ErrCorrupt
	}
	for _, entry := range entries {
		if entry.kind != bitmapAttr {
			return f.ErrCorrupt
		}
	}
	root := &chain.root
	first, inBase := root.find(bitmapAttr)
	start := 0
	if !inBase {
		if entries[0].start != 0 {
			return f.ErrCorrupt
		}
		var err error
		first, err = d.tableAttribute(ctx, *root, entries[0], table, count, links.pairs[entries[0].segment.index])
		if err != nil {
			return err
		}
		start = 1
	}
	if first.kind != bitmapAttr || first.name != "" || first.flags != 0 || !first.nonresident ||
		len(first.bytes) < 64 || u64(first.bytes, 16) != 0 || u16(first.bytes, 34) != 0 ||
		first.size < (count+7)/8 || first.initialized != first.size {
		return f.ErrCorrupt
	}
	capacity := u64(first.bytes, 40)
	if capacity < uint64(first.size) || capacity > uint64(d.limit) || capacity%uint64(d.cluster) != 0 {
		return f.ErrCorrupt
	}
	runs, err := d.segment(first, d.m.ID, false)
	if err != nil {
		return err
	}
	if len(runs) == 0 || len(runs) > maxTableRuns {
		return f.ErrCorrupt
	}
	for _, entry := range entries[start:] {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := runs[len(runs)-1].End()
		if end >= first.size || entry.start != uint64(end/d.cluster) {
			return f.ErrCorrupt
		}
		next, err := d.tableAttribute(ctx, *root, entry, table, count, links.pairs[entry.segment.index])
		if err != nil {
			return err
		}
		more, err := d.segment(next, d.m.ID, false)
		if err != nil {
			return err
		}
		if len(more) == 0 || len(runs)+len(more) > maxTableRuns || uint64(more[len(more)-1].End()) > capacity {
			return f.ErrCorrupt
		}
		runs = append(runs, more...)
	}
	if uint64(runs[len(runs)-1].End()) != capacity {
		return f.ErrCorrupt
	}
	first.joined = runs
	if inBase {
		for i := range root.attrs {
			if root.attrs[i].kind == bitmapAttr {
				root.attrs[i] = first
				break
			}
		}
	} else {
		root.attrs = append(root.attrs, first)
	}
	chain.bitmapLinks = len(entries)
	chain.bitmapSegments = 1 + len(entries) - start
	return nil
}
