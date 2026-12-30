package engine

import c "github.com/zorrozou/dre/internal/contracts"

// Validate the topology and its physical witnesses independently of
// the driver. All leaf IDs and nodes must partition the non-root pages.
// The first accepted leaf reserves its entire tree for this owner.
func validIndexRoutes(x *c.DirectoryIndexProof, j *c.DirectoryJournal, size int64, w c.Span, seen map[int64]bool, logs map[uint32]bool, first bool) bool {
	if size < 1024 || size > 65536 || size&(size-1) != 0 || x.LeafCount == 0 || x.LeafCount >= c.MaxDirectoryIndexBlocks || x.LogicalLeaf == 0 {
		return false
	}
	// Reserve journal block numbers in addition to member offsets. No two
	// observations in the accepted ring window can reuse a journal block.
	if first {
		if logs[x.RootLogBlock] {
			return false
		}
		logs[x.RootLogBlock] = true
	}
	rootLimit := (size-32)/8 - 1
	if x.Interior == nil {
		return x.LogicalNode == 0 && x.LogicalLeaf <= x.LeafCount && int64(x.LeafCount) <= rootLimit
	}
	nodes := x.Interior.Nodes
	if len(nodes) == 0 || len(nodes) > c.MaxDirectoryIndexNodes || int64(len(nodes)) > rootLimit {
		return false
	}
	total := len(nodes) + int(x.LeafCount)
	if total >= c.MaxDirectoryIndexBlocks || x.LogicalLeaf > uint32(total) || x.LogicalNode == 0 {
		return false
	}
	used := make([]bool, total+1)
	count := uint32(0)
	matched := false
	for _, node := range nodes {
		if node.Logical == 0 || node.Logical > uint32(total) || used[node.Logical] || node.LogBlock == 0 ||
			first && logs[node.LogBlock] || node.Sequence != j.Sequence && j.Sequence-node.Sequence != 1+x.EmptyBefore ||
			len(node.Leaves) == 0 || int64(len(node.Leaves)) > (size-8)/8-1 {
			return false
		}
		if first {
			logs[node.LogBlock] = true
		}
		used[node.Logical] = true
		for _, offset := range []int64{node.HomeOffset, node.Offset} {
			if offset%size != 0 || !w.Contains(c.Span{Offset: offset, Length: size}) || offset == x.RootOffset {
				return false
			}
			if first {
				if seen[offset] {
					return false
				}
				seen[offset] = true
			}
		}
		for _, leaf := range node.Leaves {
			if leaf == 0 || leaf > uint32(total) || used[leaf] {
				return false
			}
			used[leaf] = true
			count++
			if leaf == x.LogicalLeaf && node.Logical == x.LogicalNode {
				matched = true
			}
		}
	}
	return matched && count == x.LeafCount
}
