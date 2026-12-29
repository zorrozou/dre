package ext4

import (
	"bytes"
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Files edited after unlink may have separately allocated physical
// runs. Only inline roots with four or fewer written extents can enter
// this path. Keep every previously owned logical block at its address.
type editRun struct{ logical, start, count int64 }
type editLayout struct {
	runs   [4]editRun
	n      int
	blocks int64 // allocated blocks, excluding sparse ranges
}

// Only full, interior holes can be derived from this root. The logical
// end, unlike i_blocks, includes them. Compare allocation at this end;
// using the count of physical blocks would drop data following a hole.
func (m editLayout) end() int64 {
	if m.n < 1 || m.n > len(m.runs) {
		return 0
	}
	last := m.runs[m.n-1]
	return last.logical + last.count
}

func readEditLayout(v inode, block int64) (editLayout, bool) {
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
		if (i == 0 && r.logical != 0) || r.logical < end || r.start == 0 || r.count <= 0 || r.count > 32768 {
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
	if end != (v.size-1)/block+1 || (end != m.blocks && end > maxOrphanBlocks) || m.blocks*(block/512) != int64(u32(v.bytes, 28)) {
		return editLayout{}, false
	}
	return m, true
}

// Prefix means the same run boundaries and physical starts, with at
// most the final run shortened. Do not infer relocation or regrouping.
func (m editLayout) prefixOf(full editLayout) bool {
	if m.n < 1 || m.n > full.n || full.n > len(m.runs) || m.blocks > full.blocks {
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

func (o *closedOrphan) fragmented(live inode) bool {
	if !editCore(live) || u16(live.bytes, 42) > 1 {
		return true
	}
	for _, v := range o.revisions {
		if !editCore(v.in) || u16(v.in.bytes, 42) > 1 {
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
	var out []editGroup
	for _, r := range m.runs[:m.n] {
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
	first, ok := readEditLayout(live, d.block)
	if !ok {
		return f.ErrCorrupt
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
