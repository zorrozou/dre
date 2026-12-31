package xfs

import (
	"context"
	"crypto/sha256"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// One or two levels of hash routing. Only the metadata mappings already observed
// during the ownership walk may supply pages, never a child pointer alone.
const v4FreeOffset int64 = 2 * v4LeafOffset
const (
	v4NodeLimit        = 1024
	v4DirectoryExtents = 2048
	v4DirectoryPages   = 4096
	v4DirectoryBytes   = 16 << 20
	v4DirectoryKeys    = 1 << 18
)

type v4DirectoryBlocks struct {
	data       []int64
	root, free int64
	moreFree   []int64
	children   map[int64]int64 // logical directory bytes -> member bytes
}

func (d *disk) v4DirectoryBlocks(in inode) (v4DirectoryBlocks, error) {
	var empty, m v4DirectoryBlocks
	size := d.dirBlock
	if size < 512 || size > 65536 || !pow2(size) || d.block < 512 || !pow2(d.block) || size%d.block != 0 ||
		in.size < size || in.size%size != 0 || in.size/size > v4DirectoryPages || in.size > v4DirectoryBytes ||
		in.count < 2 || in.count > v4DirectoryExtents || in.count > uint64(len(in.body)/16) || d.agblocks <= 0 {
		return empty, f.ErrGap
	}
	// A zero in this array denotes a gap in the complete on-disk map.
	// It may only be skipped after the free index and all leaf addresses
	// confirm it. A failed read never creates a zero in this map.
	m.data = make([]int64, in.size/size)
	m.children = make(map[int64]int64)
	var next int64
	for i := 0; i < int(in.count); i++ {
		x, e := d.extent(in.body[i*16:])
		if e != nil || x.unwritten || x.logical < next || x.logical >= (v4FreeOffset+int64(v4TableCount(size, int(in.size/size)))*size)/d.block || x.length <= 0 || x.length > v4DirectoryPages*(size/d.block) {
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
				m.data[logical/size] = physical
			case logical == v4LeafOffset:
				m.root = physical
			case logical > v4LeafOffset && logical < v4FreeOffset:
				if len(m.children) >= v4NodeLimit {
					return empty, f.ErrGap
				}
				m.children[logical] = physical
			case logical == v4FreeOffset:
				m.free = physical
			case logical > v4FreeOffset:
				if m.free == 0 || logical != v4FreeOffset+int64(1+len(m.moreFree))*size || 1+len(m.moreFree) >= v4TableCount(size, int(in.size/size)) {
					return empty, f.ErrGap
				}
				m.moreFree = append(m.moreFree, physical)
			default:
				return empty, f.ErrGap
			}
		}
	}
	if m.data[0] == 0 || m.data[len(m.data)-1] == 0 || m.root == 0 || (len(m.children) > 0) != (m.free != 0) || m.free != 0 && !m.tableShape(size) {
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
	children := len(m.children)
	if size < 512 || size > 65536 || !pow2(size) || block < 512 || block > size || !pow2(block) || !m.tableShape(size) ||
		children < 2 || children > v4NodeLimit || m.root <= 0 || m.free <= 0 || read == nil {
		return empty, f.ErrCorrupt
	}
	routes, branches, e := v4Routes(ctx, m, block, root, read)
	if e != nil {
		return empty, e
	}
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	free, tables, e := m.readTables(ctx, size, read)
	if e != nil {
		return empty, e
	}
	out, e := startV4Leaf(root, m.root, m.data, free, 0)
	if e != nil {
		return empty, e
	}
	out.ref.NodeLeaves = len(routes)
	out.ref.NodeBranches = len(branches)
	out.node = &f.DirectoryNode{Branches: branches, Free: tables[0]}
	if len(tables) > 1 {
		out.node.MoreFree = tables[1:]
	}
	var prev uint32
	for i, route := range routes {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		logical := int64(route.id) * block
		pos := m.children[logical]
		buf, err := read(pos)
		if err != nil {
			return empty, err
		}
		if len(buf) != len(root) || u32(buf, 0) != v4Neighbor(routes, i+1) || u32(buf, 4) != v4Neighbor(routes, i-1) || u16(buf, 8) != 0xd2ff || u16(buf, 10) != 0 {
			return empty, f.ErrCorrupt
		}
		count, stale := int(u16(buf, 12)), int(u16(buf, 14))
		if count < 1 || stale > count || 16+8*count > len(buf) || u32(buf, 16) < prev || out.ref.Entries+count > v4DirectoryKeys {
			return empty, f.ErrCorrupt
		}
		last := u32(buf, 8+8*count)
		if last != route.high {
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
