package ext4

import (
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Validate a fixed tree at each step of an open-but-unlinked edit.
// Page numbers are never followed on disk; the caller supplies a
// committed journal version at the requested step.
const maxEditPages = 16

type editNode struct {
	logical, block int64
	depth          uint16
}

type editTree struct {
	nodes     []editNode
	runs      []editRun
	tailOrder uint64
}

type readEditNode func(page int64) ([]byte, uint64, error)

func editTreeRoot(v inode) bool {
	if v.size <= 0 || len(v.bytes) < 100 {
		return false
	}
	depth, n := u16(v.bytes, 46), u16(v.bytes, 42)
	if depth < 1 || depth > 2 || n < 1 || n > 4 || !editHeader(v, depth) {
		return false
	}
	return u32(v.bytes, 52) == 0 && (u32(v.bytes, 56) != 0 || u16(v.bytes, 60) != 0) && u16(v.bytes, 62) == 0
}

func readEditTree(ctx context.Context, v inode, unit, blocks int64, read readEditNode) (editTree, error) {
	if !editTreeRoot(v) || unit < 1024 || unit > 65536 || unit&(unit-1) != 0 || read == nil {
		return editTree{}, f.ErrCorrupt
	}
	length := (v.size-1)/unit + 1
	if length > maxOrphanBlocks {
		return editTree{}, f.ErrCorrupt
	}
	w := editWalk{v: v, unit: unit, blocks: blocks, read: read, owned: make(map[int64]bool)}
	if e := w.visit(ctx, v.bytes[40:100], u16(v.bytes, 46), 0, length, 0); e != nil {
		return editTree{}, e
	}
	if len(w.tree.runs) < 5 || w.end != length || int64(u32(v.bytes, 28)) != (length+int64(len(w.tree.nodes)))*(unit/512) {
		return editTree{}, f.ErrCorrupt
	}
	return w.tree, nil
}

type editWalk struct {
	v            inode
	unit, blocks int64
	read         readEditNode
	owned        map[int64]bool
	end          int64
	tree         editTree
}

func (w *editWalk) visit(ctx context.Context, b []byte, depth uint16, lo, hi, page int64) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if lo != w.end || lo >= hi || len(b) < 12 {
		return f.ErrCorrupt
	}
	n := int(u16(b, 2))
	if n < 1 || n > (len(b)-12)/12 {
		return f.ErrCorrupt
	}
	if page != 0 {
		capacity := int((w.unit - 12) / 12)
		tail := 12 + 12*capacity
		if int64(len(b)) != w.unit || u16(b, 0) != 0xf30a || int(u16(b, 4)) != capacity ||
			u16(b, 6) != depth || u32(b, 8) != 0 || int64(u32(b, 12)) != lo || rawCRC(w.v.seed, b[:tail]) != u32(b, tail) {
			return f.ErrCorrupt
		}
	}
	if depth == 0 {
		return w.leaf(b, hi, page)
	}
	if n > maxEditPages-len(w.tree.nodes) {
		return f.ErrCorrupt
	}
	for i := 0; i < n; i++ {
		if e := ctx.Err(); e != nil {
			return e
		}
		p := 12 + i*12
		child := editNode{int64(u32(b, p)), int64(u32(b, p+4)) | int64(u16(b, p+8))<<32, depth - 1}
		stop := hi
		if i+1 < n {
			stop = int64(u32(b, p+12))
		}
		if child.logical != w.end || child.logical >= stop || stop > hi || u16(b, p+10) != 0 ||
			child.block <= 0 || child.block >= w.blocks || w.owned[child.block] || len(w.tree.nodes) >= maxEditPages {
			return f.ErrCorrupt
		}
		w.owned[child.block] = true
		w.tree.nodes = append(w.tree.nodes, child)
		raw, order, e := w.read(child.block)
		if e != nil {
			return e
		}
		if int64(len(raw)) != w.unit {
			return f.ErrCorrupt
		}
		if child.depth == 0 {
			w.tree.tailOrder = order
		}
		if e := w.visit(ctx, raw, child.depth, child.logical, stop, child.block); e != nil {
			return e
		}
	}
	return nil
}

func (w *editWalk) leaf(b []byte, hi, page int64) error {
	entries, e := decodeLeaf(b, page, w.blocks)
	if e != nil {
		return e
	}
	if len(entries) == 0 || len(entries) > maxOrphanBlocks-len(w.tree.runs) {
		return f.ErrCorrupt
	}
	for _, r := range entries {
		if r.logical != w.end || r.unwritten || r.count > hi-w.end {
			return f.ErrCorrupt
		}
		for x := r.physical; x < r.physical+r.count; x++ {
			if w.owned[x] {
				return f.ErrCorrupt
			}
			w.owned[x] = true
		}
		w.tree.runs = append(w.tree.runs, editRun{r.logical, r.physical, r.count})
		w.end += r.count
	}
	if w.end != hi {
		return f.ErrCorrupt
	}
	return nil
}

// No new index pages, shifting split keys or regrouping of runs.
// If the allocation changes, the last leaf itself must be present in
// this commit. A stale, previously committed leaf cannot explain it.
func (old editTree) followedBy(next editTree, before, after int64, order uint64, unlinked bool) error {
	if !slices.Equal(old.nodes, next.nodes) {
		return f.ErrCorrupt
	}
	if before == after {
		if !slices.Equal(old.runs, next.runs) {
			return f.ErrCorrupt
		}
		return nil
	}
	if !unlinked || next.tailOrder != order || old.tailOrder == next.tailOrder {
		return f.ErrGap
	}
	if before < after && !leafPrefix(old.runs, next.runs) || before > after && !leafPrefix(next.runs, old.runs) {
		return f.ErrCorrupt
	}
	return nil
}
