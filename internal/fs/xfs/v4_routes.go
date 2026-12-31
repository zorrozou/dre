package xfs

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// All route pointers use filesystem blocks, including when a directory
// block spans several of them. Only look up pages in the census mapping.
type v4Route struct {
	id, high uint32
}

func v4Neighbor(list []v4Route, i int) uint32 {
	if i < 0 || i >= len(list) {
		return 0
	}
	return list[i].id
}

// One- and two-level indexes share the same leaf walk. Verify the
// complete intermediate level and exact coverage before visiting a leaf.
func v4Routes(ctx context.Context, m v4DirectoryBlocks, block int64, root []byte, read func(int64) ([]byte, error)) ([]v4Route, []f.DirectoryNodeBranch, error) {
	size := int64(len(root))
	seen := make(map[uint32]bool, len(m.children))
	routes := func(buf []byte, level uint16, prev, next uint32) ([]v4Route, error) {
		if len(buf) != len(root) || len(buf) < 16 || u32(buf, 0) != next || u32(buf, 4) != prev || u16(buf, 8) != 0xfebe || u16(buf, 10) != 0 || u16(buf, 14) != level {
			return nil, f.ErrCorrupt
		}
		count := int(u16(buf, 12))
		if count < 1 || count > len(m.children)-len(seen) || 16+8*count > len(buf) {
			return nil, f.ErrCorrupt
		}
		list := make([]v4Route, 0, count)
		var high uint32
		for j := 0; j < count; j++ {
			h, id := u32(buf, 16+8*j), u32(buf, 20+8*j)
			logical := int64(id) * block
			if h < high || logical <= v4LeafOffset || logical >= v4FreeOffset || logical%size != 0 || m.children[logical] <= 0 || seen[id] {
				return nil, f.ErrCorrupt
			}
			list = append(list, v4Route{id, h})
			high = h
			seen[id] = true
		}
		return list, nil
	}
	if len(root) < 16 {
		return nil, nil, f.ErrCorrupt
	}
	height := u16(root, 14)
	if height != 1 && height != 2 {
		return nil, nil, f.ErrCorrupt
	}
	top, err := routes(root, height, 0, 0)
	if err != nil || len(top) < 2 {
		return nil, nil, f.ErrCorrupt
	}
	leaves := top
	var branches []f.DirectoryNodeBranch
	if height == 2 {
		if len(top) > len(m.children)/2 {
			return nil, nil, f.ErrCorrupt
		}
		leaves = make([]v4Route, 0, len(m.children)-len(top))
		for i, part := range top {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			logical := int64(part.id) * block
			pos := m.children[logical]
			buf, err := read(pos)
			if err != nil {
				return nil, nil, err
			}
			row, err := routes(buf, 1, v4Neighbor(top, i-1), v4Neighbor(top, i+1))
			if err != nil || row[len(row)-1].high != part.high || i > 0 && row[0].high < top[i-1].high {
				return nil, nil, f.ErrCorrupt
			}
			branches = append(branches, f.DirectoryNodeBranch{
				DirectoryMapPage: v4PageProof(buf, pos), Logical: logical, Leaves: len(row), LastHash: part.high,
			})
			leaves = append(leaves, row...)
		}
	}
	if len(seen) != len(m.children) {
		return nil, nil, f.ErrCorrupt
	}
	return leaves, branches, nil
}
