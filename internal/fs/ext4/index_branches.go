package ext4

import (
	"bytes"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Both journal views and the current page must prove the same node.
// Other transactions may not stand in for a missing logged page.
func (l *directoryLog) indexNodeVersion(block int64, base uint64, slots [3]int, records [3]inode) (parentVersion, error) {
	d := l.d
	loc, ok := d.directoryBlocks[uint64(block)]
	if !ok || loc.index != indexNode || loc.dir.num != records[0].num || loc.seed != records[0].seed || d.reservedFor(block, records[0].num) {
		return parentVersion{}, f.ErrCorrupt
	}
	if e := l.indexBlockInUse(block, slots); e != nil {
		return parentVersion{}, e
	}
	old, e := l.snapshotPage(block, base, slots[1], records[1])
	if e != nil {
		return parentVersion{}, e
	}
	next, e := l.snapshotPage(block, base, slots[0], records[0])
	if e != nil {
		return parentVersion{}, e
	}
	if old.at != slots[2] && old.at != slots[1] || old.at != next.at || old.base != next.base || old.logBlock != next.logBlock || !bytes.Equal(old.data, next.data) {
		return parentVersion{}, f.ErrCorrupt
	}
	now, e := d.read(l.ctx, block*d.block, d.block)
	if e != nil {
		return parentVersion{}, e
	}
	if !bytes.Equal(now, old.data) {
		return parentVersion{}, f.ErrCorrupt
	}
	return old, nil
}

// The active traversal deliberately omits index nodes from the list of
// directory entries. Check their reservations separately, and classify
// every historical page before interpreting one of them as a leaf.
func (l *directoryLog) indexBranches(root parentVersion, up uint32, blocks []int64, base uint64, slots [3]int, records [3]inode, proof *f.DirectoryIndexProof) ([]uint32, error) {
	d := l.d
	if root.data[30] > 1 || len(blocks) != int(root.record.size/d.block) {
		return nil, f.ErrGap
	}
	parent := make([]uint32, len(blocks))
	var nodes []f.DirectoryIndexNode
	roles, e := d.indexLayout(root.data, root.record, up, func(id uint32) ([]byte, error) {
		if len(nodes) >= f.MaxDirectoryIndexNodes {
			return nil, f.ErrGap
		}
		node, err := l.indexNodeVersion(blocks[id], base, slots, records)
		if err != nil {
			return nil, err
		}
		count := d.nodeCount(node.data, node.record.seed)
		if count == 0 {
			return nil, f.ErrCorrupt
		}
		rec := f.DirectoryIndexNode{Logical: id, HomeOffset: blocks[id] * d.block, Offset: node.base, LogBlock: node.logBlock, Sequence: l.reader.h.index.Transactions[node.at].Sequence}
		for i := 0; i < count; i++ {
			child := u32(node.data, 12+8*i)
			if child == 0 || uint64(child) >= uint64(len(parent)) || parent[child] != 0 {
				return nil, f.ErrCorrupt
			}
			parent[child] = id
			rec.Leaves = append(rec.Leaves, child)
		}
		nodes = append(nodes, rec)
		return node.data, nil
	})
	if e != nil {
		return nil, e
	}
	if len(nodes) != 0 {
		proof.Interior = &f.DirectoryIndexTree{Nodes: nodes}
		proof.LeafCount = uint32(len(blocks) - 1 - len(nodes))
		for id, kind := range roles {
			if kind == indexNode {
				parent[id] = uint32(id)
			}
		}
	}
	return parent, nil
}
