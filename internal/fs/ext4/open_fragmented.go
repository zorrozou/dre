package ext4

import (
	"bytes"
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Files edited after unlink may have separately allocated physical
// runs. Only inline roots with four or fewer allocated extents can enter
// this path. Keep every previously owned logical block at its address.
type editRun struct{ logical, start, count int64 }
type editLayout struct {
	runs     [4]editRun
	reserved [4]bool
	n        int
	blocks   int64 // allocated blocks, excluding sparse ranges
}

// End of the last allocated run in logical blocks. It includes leading and
// interior holes but excludes any trailing sparse bytes. The count of
// allocated blocks alone would drop data following a hole.
func (m editLayout) end() int64 {
	if m.n < 1 || m.n > len(m.runs) {
		return 0
	}
	last := m.runs[m.n-1]
	return last.logical + last.count
}

// The variable-length path requires written data at both ends and no
// reservations. Edge holes and reservations require a fixed layout.
func readEditLayout(v inode, block int64) (editLayout, bool) {
	m, ok := writtenEditRoot(v, block)
	if !ok || m.runs[0].logical != 0 || m.end() != (v.size-1)/block+1 {
		return editLayout{}, false
	}
	return m, true
}

func writtenEditRoot(v inode, block int64) (editLayout, bool) {
	m, ok := committedEditRoot(v, block)
	if !ok || m.written() != m.n {
		return editLayout{}, false
	}
	return m, true
}

func (m editLayout) written() int {
	count := 0
	for i := 0; i < m.n && i < len(m.reserved); i++ {
		if !m.reserved[i] {
			count++
		}
	}
	return count
}

// Count only logical bytes below EOF, never the tail of the last block.
func (m editLayout) reservedBytes(size, block int64) int64 {
	var n int64
	for i, r := range m.runs {
		if m.reserved[i] {
			n += min(r.count*block, size-r.logical*block)
		}
	}
	return n
}

// Allocation includes unwritten reservations. Retain the state of each
// slot: a later conversion to written data is not a fixed layout.
func committedEditRoot(v inode, block int64) (editLayout, bool) {
	var m editLayout
	if !editCore(v) || v.size <= 0 || block < 1024 || block > 65536 || block&(block-1) != 0 {
		return m, false
	}
	m.n = int(u16(v.bytes, 42))
	if m.n < 1 || m.n > len(m.runs) {
		return editLayout{}, false
	}
	var end int64
	for i := 0; i < m.n; i++ {
		b := v.bytes[52+12*i:]
		r := editRun{int64(u32(b, 0)), int64(u32(b, 8)) | int64(u16(b, 6))<<32, int64(u16(b, 4))}
		if r.count > 32768 {
			m.reserved[i] = true
			r.count -= 32768
		}
		if r.logical < end || r.start == 0 || r.count <= 0 {
			return editLayout{}, false
		}
		for _, earlier := range m.runs[:i] {
			if r.start < earlier.start+earlier.count && earlier.start < r.start+r.count {
				return editLayout{}, false
			}
		}
		m.runs[i] = r
		m.blocks += r.count
		end = r.logical + r.count
	}
	limit := (v.size-1)/block + 1
	if m.written() == 0 || end > limit || ((limit != m.blocks || m.written() != m.n) && limit > maxOrphanBlocks) || m.blocks*(block/512) != int64(u32(v.bytes, 28)) {
		return editLayout{}, false
	}
	return m, true
}

// Prefix means the same run boundaries and physical starts, with at
// most the final run shortened. Do not infer relocation or regrouping.
func (m editLayout) prefixOf(full editLayout) bool {
	if m.n < 1 || m.n > full.n || full.n > len(m.runs) || m.blocks > full.blocks || m.written() != m.n || full.written() != full.n {
		return false
	}
	for i, r := range m.runs[:m.n] {
		b := full.runs[i]
		if r.logical != b.logical || r.start != b.start || r.count > b.count || i+1 < m.n && r.count != b.count {
			return false
		}
	}
	return true
}

// Edge holes require the same file size and block mapping. Unwritten
// state changes require a separate conversion proof below. Missing
// sectors never count as holes.
func (m editLayout) boundaries(v inode, block int64) (int64, int64) {
	return m.runs[0].logical * block, max(int64(0), v.size-m.end()*block)
}

func (m editLayout) fixedRevision(live, v inode, block int64) bool {
	if v.size != live.size {
		return false
	}
	x, ok := committedEditRoot(v, block)
	return ok && m == x
}

func (o *closedOrphan) verifyFixedEdges(ctx context.Context, d *disk, h *history, live inode, order int, m editLayout) error {
	if m.fixedRevision(live, o.last, d.block) {
		for _, r := range o.revisions {
			if !m.fixedRevision(live, r.in, d.block) {
				return f.ErrCorrupt
			}
		}
	} else if len(o.reservationFills(live, d.block, m)) == 0 {
		return f.ErrCorrupt
	}
	groups, e := m.groups(ctx, d)
	if e != nil {
		return e
	}
	end := m.end()
	for t := order; t >= o.release; t-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := end
		if t == o.release {
			length = 0
		}
		for _, g := range groups {
			if e := g.verify(ctx, closeProof{d, h, t, o}, end, length); e != nil {
				return e
			}
		}
	}
	return nil
}

func needsGroupProof(v inode) bool {
	// An unaligned EOF still fits inside its last allocated block. A
	// single run shorter than i_size must go through the sparse checks.
	return !editCore(v) || u16(v.bytes, 42) > 1 || int64(u32(v.bytes, 28))*512 < v.size
}

func (o *closedOrphan) fragmented(live inode) bool {
	if needsGroupProof(live) {
		return true
	}
	for _, v := range o.revisions {
		if needsGroupProof(v.in) {
			return true
		}
	}
	return false
}

type editChunk struct {
	run   editRun
	index int64
}
type editGroup struct {
	number int64
	chunks []editChunk
}

func (m editLayout) groups(ctx context.Context, d *disk) ([]editGroup, error) {
	if d.bpg <= 0 || m.n < 1 || m.n > len(m.runs) || m.blocks > maxOrphanBlocks {
		return nil, f.ErrCorrupt
	}
	return groupEdits(ctx, d, m.runs[:m.n])
}

func groupEdits(ctx context.Context, d *disk, runs []editRun) ([]editGroup, error) {
	if d.bpg <= 0 || len(runs) == 0 {
		return nil, f.ErrCorrupt
	}
	var out []editGroup
	for _, r := range runs {
		if r.count <= 0 || r.count > maxOrphanBlocks {
			return nil, f.ErrCorrupt
		}
		if r.start < d.first || r.start > d.blocks-r.count {
			return nil, f.ErrCorrupt
		}
		group, idx := (r.start-d.first)/d.bpg, (r.start-d.first)%d.bpg
		if idx > d.bpg-r.count {
			return nil, f.ErrCorrupt
		}
		for block := r.start; block < r.start+r.count; block++ {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			if d.metadataBlock(block) {
				return nil, f.ErrCorrupt
			}
		}
		i := 0
		for i < len(out) && out[i].number != group {
			i++
		}
		if i == len(out) {
			out = append(out, editGroup{number: group})
		}
		out[i].chunks = append(out[i].chunks, editChunk{r, idx})
	}
	return out, nil
}

func (g editGroup) verify(ctx context.Context, p closeProof, previous, length int64) error {
	changed := false
	for _, c := range g.chunks {
		r := c.run
		if max(min(previous, length), r.logical) < min(max(previous, length), r.logical+r.count) {
			changed = true
		}
	}
	mask, e := p.allocationPage(ctx, g.number, false, changed)
	if e != nil {
		return e
	}
	for _, c := range g.chunks {
		for i := int64(0); i < c.run.count; i++ {
			id := c.index + i
			if id < 0 || id/8 >= int64(len(mask)) || (mask[id/8]&(1<<uint(id%8)) != 0) != (c.run.logical+i < length) {
				return f.ErrGap
			}
		}
	}
	return nil
}

func (o *closedOrphan) verifyFragmented(ctx context.Context, d *disk, h *history, live inode, order int) error {
	first, ok := committedEditRoot(live, d.block)
	if !ok {
		return f.ErrCorrupt
	}
	if head, tail := first.boundaries(live, d.block); head > 0 || tail > 0 || first.written() != first.n {
		return o.verifyFixedEdges(ctx, d, h, live, order, first)
	}
	largest := first
	for _, r := range o.revisions {
		v, ok := readEditLayout(r.in, d.block)
		if !ok {
			return f.ErrCorrupt
		}
		if v.blocks > largest.blocks {
			largest = v
		}
	}
	if !first.prefixOf(largest) {
		return f.ErrCorrupt
	}
	for _, r := range o.revisions {
		v, ok := readEditLayout(r.in, d.block)
		if !ok || !v.prefixOf(largest) {
			return f.ErrCorrupt
		}
	}
	groups, e := largest.groups(ctx, d)
	if e != nil {
		return e
	}
	previous := first.end()
	for t := order; t >= o.release; t-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := first.end()
		if t == o.release {
			length = 0
		} else if t <= o.unlink {
			v, ok := readEditLayout(o.atOrder(t), d.block)
			if !ok || !v.prefixOf(largest) {
				return f.ErrCorrupt
			}
			length = v.end()
		}
		p := closeProof{d, h, t, o}
		for _, g := range groups {
			if err := g.verify(ctx, p, previous, length); err != nil {
				return err
			}
		}
		previous = length
	}
	return nil
}

// The kernel can retain logical offsets after removing all mappings.
// Each active slot must lose its address and length. Offsets in the last
// active slots may survive. Bytes beyond the last declared entry are
// not extents and must be unchanged across the final close.
func (o *closedOrphan) clearedRoots(now inode) bool {
	if !editCore(now) || u16(now.bytes, 42) != 0 {
		return false
	}
	if !editCore(o.last) {
		return false
	}
	n := int(u16(o.last.bytes, 42))
	if n < 1 || n > 4 {
		return false
	}
	for i := 0; i < n; i++ {
		at := 52 + 12*i
		if u32(now.bytes, at+4) != 0 || u32(now.bytes, at+8) != 0 {
			return false
		}
		if logical := u32(now.bytes, at); logical != 0 && logical != u32(o.last.bytes, at) {
			return false
		}
	}
	return bytes.Equal(now.bytes[52+12*n:100], o.last.bytes[52+12*n:100])
}
