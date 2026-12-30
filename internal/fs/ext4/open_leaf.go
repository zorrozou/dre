package ext4

import (
	"bytes"
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	versions "github.com/zorrozou/dre/pkg/history"
)

// A single, stable pointer to the first logical block. Never treat
// the unused inode slots as entries. The page must be in the journal.
func editLeafRoot(v inode) bool {
	return editHeader(v, 1) && v.size > 0 && u16(v.bytes, 42) == 1 &&
		u32(v.bytes, 52) == 0 && (u32(v.bytes, 56) != 0 || u16(v.bytes, 60) != 0) &&
		u16(v.bytes, 62) == 0
}

func sameEditForm(a, b inode) bool {
	if editCore(a) {
		return editCore(b)
	}
	return editLeafRoot(a) && editLeafRoot(b) && bytes.Equal(a.bytes[40:100], b.bytes[40:100])
}

func editLeafPage(v inode) int64 {
	return int64(u32(v.bytes, 56)) | int64(u16(v.bytes, 60))<<32
}

// Only a written, gapless prefix, bounded by the file size and the
// exact sector count (including the leaf). Apply the same layout and
// node CRC checks as the final historical mapping.
func leafRevision(v inode, b []byte, blocks int64) ([]editRun, error) {
	unit := int64(len(b))
	tail := 12 + 12*((len(b)-12)/12)
	if !editLeafRoot(v) || unit < 1024 || unit > 65536 || unit&(unit-1) != 0 ||
		u32(b, 8) != 0 || rawCRC(v.seed, b[:tail]) != u32(b, tail) {
		return nil, f.ErrCorrupt
	}
	n := (v.size-1)/unit + 1
	if n > maxOrphanBlocks || int64(u32(v.bytes, 28)) != (n+1)*(unit/512) {
		return nil, f.ErrCorrupt
	}
	entries, e := decodeLeaf(b, editLeafPage(v), blocks)
	if e != nil {
		return nil, e
	}
	if len(entries) < 5 || len(entries) > maxOrphanBlocks {
		return nil, f.ErrCorrupt
	}
	var end int64
	out := make([]editRun, 0, len(entries))
	for _, r := range entries {
		if r.logical != end || r.unwritten {
			return nil, f.ErrCorrupt
		}
		out = append(out, editRun{r.logical, r.physical, r.count})
		end += r.count
	}
	if end != n {
		return nil, f.ErrCorrupt
	}
	return out, nil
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

func (o *closedOrphan) verifyOpenLeaf(ctx context.Context, d *disk, h *history, live inode, order int) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if h == nil || !editLeafRoot(live) || d.bpg <= 0 || d.block < 1024 || d.block > 65536 || h.pages == nil || order >= len(h.index.Transactions) || o.release < 0 || order <= o.release || order-o.release > maxCloseWindow {
		return f.ErrCorrupt
	}
	page := editLeafPage(live)
	if page < d.first || page >= d.blocks || d.metadataBlock(page) {
		return f.ErrCorrupt
	}
	// A release revoke ends the life of the metadata block. It is never
	// replayed, nor can a later on-disk copy fill an earlier gap.
	barrier, ok := h.revoked[uint64(page)]
	if !ok || barrier != o.release {
		return f.ErrGap
	}
	stamp := func(t int) versions.Stamp { return versions.Stamp{Timeline: h.timeline, Order: h.stamp(t).Order} }
	at, e := h.pages.At(ctx, uint64(page), stamp(o.release))
	if e != nil {
		return e
	}
	if at.State != versions.Revoked || at.Order != stamp(o.release).Order {
		return f.ErrGap
	}
	sizes := make([]int64, order-o.release+1)
	var largest, prior []editRun
	var lastRecord uint64
	for t := order; t > o.release; t-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		in := live
		if t <= o.unlink {
			in = o.atOrder(t)
		}
		if !sameEditForm(live, in) || o.reads >= maxCloseReads {
			return f.ErrGap
		}
		r, e := h.pages.At(ctx, uint64(page), stamp(t))
		if e != nil {
			return e
		}
		if r.State != versions.Present || r.Value.Target != uint64(page) {
			return f.ErrGap
		}
		o.reads++
		b, _, e := h.read(ctx, r.Value, d.block)
		if e != nil {
			return e
		}
		runs, e := leafRevision(in, b, d.blocks)
		if e != nil {
			return e
		}
		length := (in.size-1)/d.block + 1
		if prior != nil {
			previous := sizes[t+1-o.release]
			if previous == length {
				if !slices.Equal(prior, runs) {
					return f.ErrCorrupt
				}
			} else if r.Order == lastRecord || r.Order != stamp(t).Order || t > o.unlink {
				return f.ErrGap
			} else if previous < length && !leafPrefix(prior, runs) || previous > length && !leafPrefix(runs, prior) {
				return f.ErrCorrupt
			}
		}
		if largest == nil || length > largest[len(largest)-1].logical+largest[len(largest)-1].count {
			largest = runs
		}
		sizes[t-o.release] = length
		prior, lastRecord = runs, r.Order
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
	meta := editLayout{n: 1, blocks: 1}
	meta.runs[0] = editRun{0, page, 1}
	allocation, e := meta.groups(ctx, d)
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
		if e := allocation[0].verify(ctx, p, 1, min(length, 1)); e != nil {
			return e
		}
		prev = length
	}
	o.leafRuns = len(prior)
	return nil
}
