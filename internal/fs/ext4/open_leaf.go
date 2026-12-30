package ext4

import (
	"bytes"
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	versions "github.com/zorrozou/dre/pkg/history"
)

func sameEditForm(a, b inode) bool {
	if editCore(a) {
		return editCore(b)
	}
	return editTreeRoot(a) && editTreeRoot(b) && bytes.Equal(a.bytes[40:100], b.bytes[40:100])
}

// Growth may extend the last run or append more runs. A truncate
// can only reverse that operation. No relocation or regrouping.
func leafPrefix(a, b []editRun) bool {
	if len(a) == 0 || len(a) > len(b) {
		return false
	}
	i := len(a) - 1
	return slices.Equal(a[:i], b[:i]) && a[i].logical == b[i].logical &&
		a[i].start == b[i].start && a[i].count <= b[i].count
}

func (o *closedOrphan) verifyOpenTree(ctx context.Context, d *disk, h *history, live inode, order int) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if h == nil || !editTreeRoot(live) || d.bpg <= 0 || d.block < 1024 || d.block > 65536 || h.pages == nil || order >= len(h.index.Transactions) || o.release < 0 || order <= o.release || order-o.release > maxCloseWindow {
		return f.ErrCorrupt
	}
	stamp := func(t int) versions.Stamp { return versions.Stamp{Timeline: h.timeline, Order: h.stamp(t).Order} }
	sizes := make([]int64, order-o.release+1)
	var largest []editRun
	var prior editTree
	for t := order; t > o.release; t-- {
		if e := ctx.Err(); e != nil {
			return e
		}
		in := live
		if t <= o.unlink {
			in = o.atOrder(t)
		}
		if !sameEditForm(live, in) {
			return f.ErrGap
		}
		when := stamp(t)
		tree, e := readEditTree(ctx, in, d.block, d.blocks, func(page int64) ([]byte, uint64, error) {
			if page < d.first || d.metadataBlock(page) {
				return nil, 0, f.ErrCorrupt
			}
			if o.reads >= maxCloseReads {
				return nil, 0, f.ErrBudget
			}
			r, e := h.pages.At(ctx, uint64(page), when)
			if e != nil {
				return nil, 0, e
			}
			if r.State != versions.Present || r.Value.Target != uint64(page) {
				return nil, 0, f.ErrGap
			}
			o.reads++
			b, _, e := h.read(ctx, r.Value, d.block)
			return b, r.Order, e
		})
		if e != nil {
			return e
		}
		length := (in.size-1)/d.block + 1
		if t != order {
			if e := prior.followedBy(tree, sizes[t+1-o.release], length, when.Order, t <= o.unlink); e != nil {
				return e
			}
		}
		if largest == nil || length > largest[len(largest)-1].logical+largest[len(largest)-1].count {
			largest = tree.runs
		}
		sizes[t-o.release] = length
		prior = tree
	}
	groups, e := groupEdits(ctx, d, largest)
	if e != nil {
		return e
	}
	for _, r := range largest {
		for no := r.start; no < r.start+r.count; no++ {
			// No data block may also act as a journal metadata target
			// in the open interval, or carry a later revoke.
			changes := h.byBlock[uint64(no)]
			if len(changes) > 0 && changes[0].order <= order || h.blocked(uint64(no), order) {
				return f.ErrCorrupt
			}
		}
	}
	// Every branch and leaf is accounted for separately. Only a
	// revoke in the actual close commit can retire an index block.
	meta := make([]editRun, 0, len(prior.nodes))
	for _, node := range prior.nodes {
		page := uint64(node.block)
		if at, ok := h.revoked[page]; !ok || at != o.release {
			return f.ErrGap
		}
		r, e := h.pages.At(ctx, page, stamp(o.release))
		if e != nil {
			return e
		}
		if r.State != versions.Revoked || r.Order != stamp(o.release).Order {
			return f.ErrGap
		}
		// Logical offset zero for each page: all are allocated throughout
		// the edit interval and released together.
		meta = append(meta, editRun{0, node.block, 1})
	}
	allocation, e := groupEdits(ctx, d, meta)
	if e != nil {
		return e
	}
	prev := sizes[order-o.release]
	for t := order; t >= o.release; t-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := closeProof{d, h, t, o}
		length := sizes[t-o.release]
		for _, g := range groups {
			if e := g.verify(ctx, p, prev, length); e != nil {
				return e
			}
		}
		for _, g := range allocation {
			if e := g.verify(ctx, p, 1, min(length, 1)); e != nil {
				return e
			}
		}
		prev = length
	}
	o.leafRuns = len(prior.runs)
	o.indexPages = len(prior.nodes)
	return nil
}
