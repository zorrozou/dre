package engine

import (
	"encoding/hex"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Check a directory's root, child routing ranges and independent free
// table. Only the first data page may carry this variable-sized evidence.
// Include all indexed pages in the same collision check as the owner.
func checkDirectoryNode(p c.DirectoryPage, w c.Span, b int64, left *int, regions *[]c.Span) bool {
	u, x := p.Leaf, p.Node
	if u.NodeLeaves == 0 {
		return x == nil && u.Entries <= 8192 && int64(20+u.Pages*2+u.Entries*8) <= p.Length
	}
	n := u.NodeLeaves
	if x == nil || n < 2 || n > 64 || n != len(x.Leaves) || n+1 > *left || u.Entries > 32768 ||
		int64(16+n*8) > p.Length || int64(16+u.Pages*2) > p.Length {
		return false
	}
	record := func(a c.DirectoryMapPage) bool {
		if a.Length != p.Length || a.Offset%b != 0 || !w.Contains(a.Span) || len(a.SHA256) != 64 {
			return false
		}
		h, e := hex.DecodeString(a.SHA256)
		if e != nil || hex.EncodeToString(h) != a.SHA256 {
			return false
		}
		*regions = append(*regions, a.Span)
		return true
	}
	if !record(x.Free) {
		return false
	}
	seen := map[int64]bool{}
	entries, stale := 0, 0
	var last uint32
	for _, r := range x.Leaves {
		if r.Logical <= 1<<35 || r.Logical >= 1<<36 || r.Logical%p.Length != 0 || seen[r.Logical] ||
			r.Entries < 1 || r.Entries > 8192 || int64(16+8*r.Entries) > p.Length || r.Stale < 0 || r.Stale > r.Entries ||
			r.FirstHash < last || r.LastHash < r.FirstHash || r.Entries == 1 && r.LastHash != r.FirstHash ||
			!record(r.DirectoryMapPage) {
			return false
		}
		last = r.LastHash
		seen[r.Logical] = true
		entries += r.Entries
		stale += r.Stale
	}
	*left -= n + 1
	return entries == u.Entries && stale == u.Stale
}

// A visible entry must fit in at least one routed hash range and in the
// corresponding active or stale count. Equal hashes may cross a split.
// Process in increasing hash order rather than physical data-page order.
type directoryNodeCounts struct {
	node        *c.DirectoryNode
	live, slack []uint32
}

func (x *directoryNodeCounts) fits(keys []uint32, stale bool) bool {
	slices.Sort(keys)
	n := 0
	for _, r := range x.node.Leaves {
		available := r.Stale
		if !stale {
			available = r.Entries - r.Stale
		}
		for n < len(keys) && keys[n] <= r.LastHash && available > 0 {
			if keys[n] < r.FirstHash {
				return false
			}
			n++
			available--
		}
	}
	return n == len(keys)
}
