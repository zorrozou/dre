package ntfs

import (
	"context"
	"fmt"
	"maps"
	"math/bits"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	maxIndexTreeBytes = 8 << 20
	maxIndexBytes     = 32 << 20
	maxIndexDepth     = 8
	maxIndexTreePages = 2048
)

// The default scanner never enters this path. Iterate by record number
// so that the read budget and the hints are independent of map order.
func (d *disk) collectPages(ctx context.Context, claims *pageClaims, op Driver) error {
	remaining := int64(maxIndexBytes)
	// Give previously supported directories first use of the same budget.
	var ids []uint64
	if op.directoryPages {
		ids = slices.Sorted(maps.Keys(d.parents))
		ids = slices.DeleteFunc(ids, func(id uint64) bool { return id < 24 })
	}
	if op.rootPages {
		if _, ok := d.parents[5]; ok {
			ids = append(ids, 5)
		} else {
			d.pageIssues++
		}
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := d.parents[id]
		root, alloc, bitmap, ok := d.directoryAttributes(dir)
		if alloc.kind == 0 && bitmap.kind == 0 {
			continue
		}
		if !ok || claims.unknown || d.unknownMetadata > 0 || d.pageNames.limited ||
			alloc.kind == 0 || !alloc.nonresident || alloc.flags != 0 ||
			alloc.size <= 0 || alloc.size > maxIndexTreeBytes || alloc.size > remaining ||
			alloc.initialized != alloc.size || alloc.size%d.indexSize != 0 || alloc.size/d.indexSize > maxIndexTreePages ||
			bitmap.kind == 0 || bitmap.nonresident || bitmap.flags != 0 || len(bitmap.bytes) == 0 || len(bitmap.bytes) > 4096 {
			d.pageIssues++
			continue
		}
		// Charge the whole logical tree even on a late validation failure.
		remaining -= alloc.size
		keys, err := d.indexTree(ctx, dir, root, alloc, bitmap.bytes, claims)
		if err != nil {
			if !isolated(err) {
				return err
			}
			d.pageIssues++
			continue
		}
		if id == 5 && !d.pageNames.fitsRoot(keys) {
			d.pageIssues++
			continue
		}
		d.pageNames.remember(keys)
	}
	return nil
}

func (d *disk) indexAllocation(ctx context.Context, dir record, a attribute, claims *pageClaims) (f.View, error) {
	runs, err := d.segment(a, d.m.ID, false)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 || runs[0].Offset != 0 || runs[len(runs)-1].End() != int64(u64(a.bytes, 40)) ||
		runs[len(runs)-1].End() != (a.size+d.cluster-1)/d.cluster*d.cluster {
		return nil, f.ErrCorrupt
	}
	// Preflight the entire mapping before the first INDX read. Include
	// all clusters of the last allocated page, even when larger than it.
	for _, r := range runs {
		if r.State != f.Data || !claims.single[f.Span{Offset: r.Physical, Length: r.Length}] {
			return nil, f.ErrCorrupt
		}
		for off := int64(0); off < r.Length; off += d.cluster {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			bit, e := d.allocated.bit(ctx, (r.Physical+off)/d.cluster)
			if e != nil {
				return nil, e
			}
			if !bit {
				return nil, f.ErrCorrupt
			}
		}
	}
	runs[len(runs)-1].Length = a.size - runs[len(runs)-1].Offset
	return d.v.Map(fmt.Sprintf("ntfs-i30-%d-%d", dir.number, dir.seq), a.size, runs)
}

func decodePage(raw []byte, sector int64, parent ref, vcn uint64) (directoryNode, error) {
	b, usa, _, err := fixup(raw, "INDX", sector)
	if err != nil || len(b) < 56 || usa < 40 || u64(b, 16) != vcn ||
		int64(usa+int(u16(b, 6))*2) > 24+int64(u32(b, 24)) {
		return directoryNode{}, f.ErrCorrupt
	}
	node, ok := indexEntries(b[24:], parent, 24, &vcn)
	if !ok {
		return directoryNode{}, f.ErrCorrupt
	}
	return node, nil
}

// Follow only live child references starting at the verified root. A
// cyclic edge, duplicate key, inconsistent depth or unreferenced active
// page rejects all external hints from this directory, never file data.
func (d *disk) indexTree(ctx context.Context, dir record, root, a attribute, bitmap []byte, claims *pageClaims) ([]directoryKey, error) {
	parent := referenceFromRecord(&dir)
	top, ok := indexEntries(root.bytes[16:], parent, root.valuePos+16, nil)
	if !ok || len(top.children) == 0 {
		return nil, f.ErrCorrupt
	}
	var visited rootVisits
	if parent.index == 5 {
		if err := d.confirmRoot(ctx, parent); err != nil {
			return nil, err
		}
	}
	unit := uint64(root.bytes[12])
	pages := uint64(a.size / d.indexSize)
	if unit == 0 || uint64(len(bitmap))*8 < pages {
		return nil, f.ErrCorrupt
	}
	active := 0
	for i, x := range bitmap {
		if x != 0 && uint64(8*i+bits.Len8(x)) > pages {
			return nil, f.ErrCorrupt
		}
		active += bits.OnesCount8(x)
	}
	if active == 0 || uint64(active) > pages {
		return nil, f.ErrCorrupt
	}
	view, e := d.indexAllocation(ctx, dir, a, claims)
	if e != nil {
		return nil, e
	}
	seen := make(map[uint64]bool)
	names := make(map[string]bool)
	var keys []directoryKey
	leaves := -1
	var visit func(directoryNode, int) error
	visit = func(node directoryNode, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > maxIndexDepth {
			return f.ErrCorrupt
		}
		if len(node.children) == 0 {
			if leaves >= 0 && depth != leaves {
				return f.ErrCorrupt
			}
			leaves = depth
		} else if depth == maxIndexDepth || len(node.children) > active-len(seen) {
			return f.ErrCorrupt
		}
		for _, id := range node.system {
			if parent.index != 5 || !visited.add(d.rootFiles, id) {
				return f.ErrCorrupt
			}
		}
		for _, k := range node.keys {
			if k.id.index >= uint64(d.count) || names[k.label.raw] || len(keys) >= 65536 {
				return f.ErrCorrupt
			}
			names[k.label.raw] = true
			keys = append(keys, k)
		}
		for _, vcn := range node.children {
			number := vcn / unit
			if vcn%unit != 0 || number >= pages || seen[number] || bitmap[number/8]&(1<<(number%8)) == 0 {
				return f.ErrCorrupt
			}
			seen[number] = true
			raw, known, err := f.Exact(ctx, view, int64(number)*d.indexSize, d.indexSize)
			if err != nil {
				return err
			}
			if !known {
				return f.ErrGap
			}
			child, err := decodePage(raw, d.sector, parent, vcn)
			if err != nil {
				return err
			}
			if err = visit(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(top, 0); err != nil {
		return nil, err
	}
	if len(seen) != active || parent.index == 5 && !visited.complete() {
		return nil, f.ErrCorrupt
	}
	return keys, nil
}
