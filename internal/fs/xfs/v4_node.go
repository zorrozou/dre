package xfs

import (
	"context"
	"crypto/sha256"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// One level of hash routing. Only the metadata mappings already observed
// during the ownership walk may supply pages, never a child pointer alone.
const v4FreeOffset int64 = 2 * v4LeafOffset
const v4NodeLimit = 64

type v4DirectoryBlocks struct {
	data       []int64
	root, free int64
	children   map[int64]int64 // logical directory bytes -> member bytes
}

func (d *disk) v4DirectoryBlocks(in inode) (v4DirectoryBlocks, error) {
	var empty, m v4DirectoryBlocks
	size := d.dirBlock
	if size < 512 || size > 65536 || !pow2(size) || d.block < 512 || !pow2(d.block) || size%d.block != 0 ||
		in.size < size || in.size%size != 0 || in.size/size > 256 || in.size > 8<<20 ||
		in.count < 2 || in.count > 257 || in.count > uint64(len(in.body)/16) || d.agblocks <= 0 {
		return empty, f.ErrGap
	}
	m.children = make(map[int64]int64)
	var next int64
	for i := 0; i < int(in.count); i++ {
		x, e := d.extent(in.body[i*16:])
		if e != nil || x.unwritten || x.logical < next || x.logical > v4FreeOffset/d.block || x.length <= 0 || x.length > 256*(size/d.block) {
			return empty, f.ErrCorrupt
		}
		next = x.logical + x.length
		lo, n := x.logical*d.block, x.length*d.block
		if lo%size != 0 || n%size != 0 {
			return empty, f.ErrGap
		}
		group, start := x.physical/d.agblocks, x.physical%d.agblocks
		if group < 0 || group >= int64(len(d.groups)) || x.physical <= 0 {
			return empty, f.ErrCorrupt
		}
		if end, res := d.groups[group].boundary(start, start+x.length); !res || end != start+x.length {
			return empty, f.ErrCorrupt
		}
		for delta := int64(0); delta < n; delta += size {
			logical, physical := lo+delta, x.physical*d.block+delta
			switch {
			case logical < in.size:
				if logical != int64(len(m.data))*size {
					return empty, f.ErrGap
				}
				m.data = append(m.data, physical)
			case logical == v4LeafOffset:
				m.root = physical
			case logical > v4LeafOffset && logical < v4FreeOffset:
				if len(m.children) >= v4NodeLimit {
					return empty, f.ErrGap
				}
				m.children[logical] = physical
			case logical == v4FreeOffset:
				m.free = physical
			default:
				return empty, f.ErrGap
			}
		}
	}
	if int64(len(m.data))*size != in.size || m.root == 0 || (len(m.children) > 0) != (m.free != 0) {
		return empty, f.ErrGap
	}
	return m, nil
}

func v4PageProof(raw []byte, pos int64) f.DirectoryMapPage {
	return f.DirectoryMapPage{Span: f.Span{Offset: pos, Length: int64(len(raw))}, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}
}

func decodeV4Node(ctx context.Context, m v4DirectoryBlocks, block int64, root []byte, read func(int64) ([]byte, error)) (v4LeafIndex, error) {
	var empty v4LeafIndex
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	size := int64(len(root))
	n, children := len(m.data), len(m.children)
	if size < 512 || size > 65536 || !pow2(size) || block < 512 || block > size || !pow2(block) || n == 0 || n > 256 || 16+2*n > len(root) ||
		children < 2 || children > v4NodeLimit || 16+8*children > len(root) || m.root <= 0 || m.free <= 0 || read == nil ||
		u64(root, 0) != 0 || u16(root, 8) != 0xfebe || u16(root, 10) != 0 || int(u16(root, 12)) != children || u16(root, 14) != 1 {
		return empty, f.ErrCorrupt
	}
	// Bind every route and every selected extent before reading a child.
	links := make([]uint32, children+2)
	seen := map[uint32]bool{}
	for i := 1; i <= children; i++ {
		id := u32(root, 12+8*i)
		logical := int64(id) * block
		if logical <= v4LeafOffset || logical >= v4FreeOffset || logical%size != 0 || m.children[logical] <= 0 || seen[id] {
			return empty, f.ErrCorrupt
		}
		links[i] = id
		seen[id] = true
	}
	free, e := read(m.free)
	if e != nil {
		return empty, e
	}
	if len(free) != len(root) || string(free[:4]) != "XD2F" || u32(free, 4) != 0 || u32(free, 8) != uint32(n) || u32(free, 12) != uint32(n) {
		return empty, f.ErrCorrupt
	}
	out, e := startV4Leaf(root, m.root, n, free, 16)
	if e != nil {
		return empty, e
	}
	out.ref.NodeLeaves = children
	out.node = &f.DirectoryNode{Free: v4PageProof(free, m.free)}
	var prev uint32
	for i := 1; i <= children; i++ {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		logical := int64(links[i]) * block
		pos := m.children[logical]
		buf, err := read(pos)
		if err != nil {
			return empty, err
		}
		if len(buf) != len(root) || u32(buf, 0) != links[i+1] || u32(buf, 4) != links[i-1] || u16(buf, 8) != 0xd2ff || u16(buf, 10) != 0 {
			return empty, f.ErrCorrupt
		}
		count, stale := int(u16(buf, 12)), int(u16(buf, 14))
		if count < 1 || stale > count || 16+8*count > len(buf) || u32(buf, 16) < prev || out.ref.Entries+count > 32768 {
			return empty, f.ErrCorrupt
		}
		last := u32(buf, 8+8*count)
		if last != u32(root, 8+8*i) {
			return empty, f.ErrCorrupt
		}
		if e = out.appendV4Leaf(ctx, buf, count, stale); e != nil {
			return empty, e
		}
		out.node.Leaves = append(out.node.Leaves, f.DirectoryNodeLeaf{
			DirectoryMapPage: v4PageProof(buf, pos), Logical: logical, FirstHash: u32(buf, 16), LastHash: last, Entries: count, Stale: stale,
		})
		prev = last
	}
	if out.ref.Entries-out.ref.Stale < 2 {
		return empty, f.ErrCorrupt
	}
	return out, ctx.Err()
}
