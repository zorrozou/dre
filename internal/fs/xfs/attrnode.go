package xfs

import (
	"bytes"
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	attrNodeHeader = 64
	attrNodeLevels = 5
	attrEntryLimit = 16384
)

type attrChild struct {
	logical uint32
	high    uint32
}

// All child pointers are logical blocks of this inode's attribute fork.
// Equal bounds are possible when two different names have the same key.
func (d *disk) attrNode(b []byte, ino uint64, pos int64, next, prior uint32, level int) ([]attrChild, error) {
	if len(b) < attrNodeHeader || int64(len(b)) != d.block || u32(b, 0) != next || u32(b, 4) != prior ||
		u16(b, 8) != 0x3ebe || u16(b, 10) != 0 || !checked(b, 12) || u64(b, 16) != uint64(pos/512) ||
		!bytes.Equal(b[32:48], d.meta) || u64(b, 48) != ino || int(u16(b, 58)) != level || level < 1 || level > attrNodeLevels || u32(b, 60) != 0 {
		return nil, f.ErrCorrupt
	}
	n := int(u16(b, 56))
	if n == 0 || n > (len(b)-attrNodeHeader)/8 {
		return nil, f.ErrCorrupt
	}
	children := make([]attrChild, 0, n)
	var last uint32
	for j := attrNodeHeader; j < attrNodeHeader+8*n; j += 8 {
		key, child := u32(b, j), u32(b, j+4)
		if key < last || child == 0 {
			return nil, f.ErrCorrupt
		}
		children = append(children, attrChild{logical: child, high: key})
		last = key
	}
	return children, nil
}

// Traverse one complete level at a time. Sibling links must agree even
// across parent boundaries. Claim each page exactly once and leave only
// external payloads for leafUser. A broken branch invalidates all names.
func (d *disk) attrTree(ctx context.Context, ino uint64, blocks map[int64]int64, root []byte, pos int64) ([]attrEntry, error) {
	if len(root) < attrNodeHeader {
		return nil, f.ErrCorrupt
	}
	if u16(root, 8) == 0x3bee {
		return d.attrLeaf(root, ino, pos)
	}
	level := int(u16(root, 58))
	pages, e := d.attrNode(root, ino, pos, 0, 0, level)
	if e != nil {
		return nil, e
	}
	seen := make(map[string]bool)
	var all []attrEntry
	for ; level > 0; level-- {
		if len(pages) > len(blocks) {
			return nil, f.ErrCorrupt
		}
		var children []attrChild
		var lower uint32
		for i, child := range pages {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			key := int64(child.logical)
			block, ok := blocks[key]
			if !ok {
				return nil, f.ErrCorrupt
			}
			if block < 0 {
				return nil, f.ErrGap
			}
			delete(blocks, key)
			var next, prior uint32
			if i > 0 {
				prior = pages[i-1].logical
			}
			if i+1 < len(pages) {
				next = pages[i+1].logical
			}
			off := block * d.block
			b, e := d.read(ctx, off, d.block)
			if e != nil {
				return nil, e
			}
			if level == 1 {
				entries, e := d.attrLeafPage(b, ino, off, next, prior, seen)
				if e != nil {
					return nil, e
				}
				if u32(b, attrLeafHeader) < lower || u32(b, attrLeafHeader+8*(len(entries)-1)) != child.high {
					return nil, f.ErrCorrupt
				}
				if len(entries) > attrEntryLimit-len(all) {
					return nil, f.ErrGap
				}
				all = append(all, entries...)
			} else {
				group, e := d.attrNode(b, ino, off, next, prior, level-1)
				if e != nil {
					return nil, e
				}
				if group[0].high < lower || group[len(group)-1].high != child.high || len(group) > len(blocks)-len(children) {
					return nil, f.ErrCorrupt
				}
				children = append(children, group...)
			}
			lower = child.high
		}
		pages = children
	}
	for i := range all {
		if all[i].user {
			all[i].source += ", attribute tree levels, child bounds, unique names and sibling links checked"
		}
	}
	return all, nil
}
