package xfs

import (
	"bytes"
	"context"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
)

// Node directories use separate data, hash index and free space areas.
// Keep these extra log pages out of the established leaf1 budget.
const (
	dirFreeType    = 12
	dirLeafNType   = 14
	dirNodeType    = 15
	maxNodeIndex   = 16
	maxNodeEntries = 4096
)

func (d *disk) rememberNode(ctx context.Context, k dirVersion, kind uint16, regions [][]byte) error {
	if d.nodeLimit || d.v4 || d.external || d.secondary {
		return nil
	}
	if d.nodePages == nil {
		d.nodePages = make(map[dirVersion]leafPage)
	}
	if _, ok := d.nodePages[k]; ok {
		d.nodePages[k] = leafPage{}
		return nil
	}
	if len(d.nodePages) >= 8192 || d.dirBlock <= 0 || d.nodeBytes > leafMemory-d.dirBlock {
		d.nodeLimit = true
		d.nodePages = nil
		return nil
	}
	d.nodePages[k] = leafPage{}
	if len(regions) < 2 {
		return nil
	}
	stamp := history.Stamp{Timeline: "xlog/" + d.id, Order: k.lsn}
	b, e := directoryPage(ctx, stamp, regions[0], regions[1:], kind)
	if e != nil {
		return ctx.Err()
	}
	if b.Size() == d.dirBlock {
		d.nodePages[k] = leafPage{kind, b}
		d.nodeBytes += d.dirBlock
	}
	return nil
}

func (d *disk) nodeBuffer(lsn uint64, pos int64, kind uint16) (*history.Buffer, error) {
	if d.nodeLimit || d.dirLimit || d.leafLimit {
		return nil, f.ErrGap
	}
	k := dirVersion{lsn, pos}
	if _, ok := d.dirPages[k]; ok {
		return nil, f.ErrCorrupt
	}
	if _, ok := d.leafPages[k]; ok {
		return nil, f.ErrCorrupt
	}
	p, ok := d.nodePages[k]
	if !ok {
		return nil, f.ErrGap
	}
	if p.kind != kind || p.buf == nil || p.buf.Size() != d.dirBlock || p.buf.Stamp() != (history.Stamp{Timeline: "xlog/" + d.id, Order: lsn}) {
		return nil, f.ErrCorrupt
	}
	return p.buf, nil
}

type nodeLayout struct {
	data  []int64
	index map[uint32]int64
	free  int64
}

// Restrict history to direct extents in this exact inode image. An
// external bmap tree would require its own historical page evidence.
func (d *disk) nodeLayout(ctx context.Context, old inode) (nodeLayout, error) {
	var out nodeLayout
	if d.block < 512 || d.block > 65536 || d.block&(d.block-1) != 0 || d.dirBlock < d.block || d.dirBlock > 65536 || d.dirBlock&(d.dirBlock-1) != 0 || d.blocks <= 0 || d.blocks > math.MaxInt64/d.block ||
		old.format != extents || old.count < 3 || old.count > maxLeafData+maxNodeIndex+1 || old.size <= 0 || old.size%d.dirBlock != 0 || old.size/d.dirBlock > maxLeafData {
		return out, f.ErrGap
	}
	spans, e := d.fork(ctx, old)
	if e != nil {
		return out, e
	}
	out.index = make(map[uint32]int64)
	unit := d.dirBlock / d.block
	root := firstLeafByte / d.block
	for i, r := range spans {
		if r.unwritten || r.physical <= 0 || r.length <= 0 || r.length%unit != 0 || r.logical%unit != 0 || r.physical > d.blocks-r.length || r.length > unit*max(maxLeafData, maxNodeIndex) {
			return out, f.ErrCorrupt
		}
		for _, p := range spans[:i] {
			if p.physical < r.physical+r.length && r.physical < p.physical+p.length {
				return out, f.ErrCorrupt
			}
		}
		for j := int64(0); j < r.length; j += unit {
			logical, pos := r.logical+j, (r.physical+j)*d.block
			switch {
			case logical == int64(len(out.data))*unit && logical < old.size/d.block:
				out.data = append(out.data, pos)
			case logical >= root && logical < root+maxNodeIndex*unit:
				if out.index[uint32(logical)] != 0 {
					return out, f.ErrCorrupt
				}
				out.index[uint32(logical)] = pos
			case logical == 2*root && out.free == 0:
				out.free = pos
			default:
				return out, f.ErrCorrupt
			}
		}
	}
	if int64(len(out.data)) != old.size/d.dirBlock || out.free == 0 || len(out.index) < 3 || out.index[uint32(root)] == 0 {
		return out, f.ErrGap
	}
	return out, nil
}

func (d *disk) nodeBests(ctx context.Context, old inode, layout nodeLayout, w *dirPagesAt) ([]byte, error) {
	b, e := d.nodeBuffer(w.stamp(layout.free, old.lsn), layout.free, dirFreeType)
	if e != nil {
		return nil, e
	}
	count := uint32(len(layout.data))
	h, e := b.Read(ctx, f.Span{Length: 64 + 2*int64(count)})
	if e != nil {
		return nil, e
	}
	if count == 0 || count > maxLeafData || string(h[:4]) != "XDF3" || u64(h, 8) != uint64(layout.free/512) || !bytes.Equal(h[24:40], d.meta) || u64(h, 40) != old.number || u32(h, 48) != 0 || u32(h, 52) != count || u32(h, 56) != count || u32(h, 60) != 0 {
		return nil, f.ErrCorrupt
	}
	return h[64:], nil
}

func (d *disk) dirIndexPage(ctx context.Context, old inode, pos int64, kind uint16, magic uint16, prev, next uint32, w *dirPagesAt) ([]byte, int64, error) {
	if pos <= 0 {
		return nil, 0, f.ErrCorrupt
	}
	b, e := d.nodeBuffer(w.stamp(pos, old.lsn), pos, kind)
	if e != nil {
		return nil, 0, e
	}
	h, e := b.Read(ctx, f.Span{Length: 64})
	if e != nil {
		return nil, 0, e
	}
	count := int64(u16(h, 56))
	if u32(h, 0) != next || u32(h, 4) != prev || u16(h, 8) != magic || u16(h, 10) != 0 || u64(h, 16) != uint64(pos/512) || !bytes.Equal(h[32:48], d.meta) || u64(h, 48) != old.number || u32(h, 60) != 0 || count == 0 || count > maxNodeEntries || 64+8*count > d.dirBlock {
		return nil, 0, f.ErrCorrupt
	}
	body, e := b.Read(ctx, f.Span{Offset: 64, Length: 8 * count})
	return body, int64(u16(h, 58)), e
}

// A single level above leafn blocks. Follow the root order, not physical
// allocation order. Validate both siblings, high keys and per-leaf stale
// counts before handing the complete index to the shared entry verifier.
func (d *disk) nodeNames(ctx context.Context, old inode, parent uint64) ([]entry, error) {
	if d.nodeLimit || len(d.nodePages) == 0 {
		return nil, f.ErrGap
	}
	layout, e := d.nodeLayout(ctx, old)
	if e != nil {
		return nil, e
	}
	return d.namesAtPages(ctx, old, parent, layout, nil)
}
func (d *disk) namesAtPages(ctx context.Context, old inode, parent uint64, layout nodeLayout, w *dirPagesAt) ([]entry, error) {
	root := uint32(firstLeafByte / d.block)
	tree, level, e := d.dirIndexPage(ctx, old, layout.index[root], dirNodeType, 0x3ebe, 0, 0, w)
	if e != nil {
		return nil, e
	}
	n := len(tree) / 8
	if level != 1 || n < 2 || n+1 != len(layout.index) {
		return nil, f.ErrCorrupt
	}
	best, e := d.nodeBests(ctx, old, layout, w)
	if e != nil {
		return nil, e
	}
	seen := map[uint32]bool{root: true}
	var joined []byte
	var stale int64
	for i := 0; i < n; i++ {
		link := u32(tree, i*8+4)
		if seen[link] || layout.index[link] == 0 {
			return nil, f.ErrCorrupt
		}
		seen[link] = true
		var prev, next uint32
		if i > 0 {
			prev = u32(tree, (i-1)*8+4)
		}
		if i+1 < n {
			next = u32(tree, (i+1)*8+4)
		}
		index, removed, e := d.dirIndexPage(ctx, old, layout.index[link], dirLeafNType, 0x3dff, prev, next, w)
		if e != nil {
			return nil, e
		}
		if len(joined)+len(index) > maxNodeEntries*8 || u32(index, len(index)-8) != u32(tree, i*8) {
			return nil, f.ErrCorrupt
		}
		var empty int64
		for off := 4; off < len(index); off += 8 {
			if u32(index, off) == 0 {
				empty++
			}
		}
		if empty != removed || empty >= int64(len(index)/8) {
			return nil, f.ErrCorrupt
		}
		if w.stamp(layout.index[link], old.lsn) == old.lsn {
			w.mark(index)
		}
		stale += removed
		joined = append(joined, index...)
	}
	return d.loggedLeafEntries(ctx, old, parent, layout.data, best, joined, stale, nil, true, w)
}
