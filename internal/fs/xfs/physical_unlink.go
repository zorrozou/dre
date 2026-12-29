package xfs

import f "github.com/zorrozou/dre/pkg/fsdriver"

// Log traversal runs backwards. A directory update with no data fork
// must lead back to a complete mapping with the same identity, size
// and extent count. The caller reserves every block in that mapping.
// No directory lookup, name or file data is inferred here.
func (a *dataRelease) checkDirectory(v inode) error {
	if later, found := a.dirs[v.number]; found {
		if v.mode != directory || v.format != extents || v.realtime || v.lsn == 0 || v.lsn >= later.lsn ||
			v.birth != later.birth || v.gen != later.gen || v.links != later.links || v.size != later.size ||
			v.count != later.count || v.forkBlocks != later.forkBlocks || !v.releaseMapped && !v.coreOnly {
			return f.ErrGap
		}
		if v.releaseMapped {
			delete(a.dirs, v.number)
		}
	}
	if v.mode == directory && v.coreOnly {
		if a.dirs == nil {
			a.dirs = make(map[uint64]inode)
		}
		if len(a.dirs) >= maxReleaseEntries {
			return f.ErrBudget
		}
		a.dirs[v.number] = v
	}
	return nil
}

// A core-only update is admissible for allocation checks only after
// reconciling it with a single linked version and checked retirement.
// This function cannot authorize an export of that incarnation.
func checkedUnlinkSource(v inode, h []inode, head uint64) bool {
	h, _, _ = stagedFork(h)
	if !v.coreOnly || v.mode != regular || v.links != 0 || v.count == 0 || v.forkBlocks < v.count || len(h) < 3 || len(h) > 10 {
		return false
	}
	old := h[len(h)-1]
	if v.forkBlocks != old.forkBlocks || !old.releaseMapped || !h[0].releaseMapped || !physicalHistory(old, h, head) {
		return false
	}
	var found bool
	for _, item := range h[1 : len(h)-1] {
		if item.releaseMapped {
			continue
		}
		if found || !item.coreOnly || item.number != v.number || item.lsn != v.lsn || item.gen != v.gen || item.birth != v.birth || item.size != v.size || item.forkBlocks != v.forkBlocks || item.count != v.count || len(item.body) != 0 {
			return false
		}
		found = true
	}
	return found
}
