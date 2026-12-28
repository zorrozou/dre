package btrfs

import (
	"fmt"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// These are physical addresses on each device. They are not filesystem
// logical addresses. A large stripe may legitimately span a superblock.
func superOffsets() [3]int64 { return [3]int64{mainSuper, 64 << 20, 256 << 30} }

// Every node has the same length for the selected root set. Remember the
// locations named by the superblock and the tree walks, even if an individual
// child or one of its replicas is unreadable. The page, key and root counts
// are bounded by the scanner. Inline payloads are validated as part of their
// containing item and never flow through the external sector reader.
func (d *disk) reservePage(at int64) {
	if validAddress(at, d.sector) && (f.Span{Offset: at, Length: d.node}).Valid() {
		d.treePages = append(d.treePages, at)
	}
}

func (d *disk) sealPages() {
	d.reservePage(d.root)
	d.reservePage(d.chunks)
	d.reservePage(d.log)
	for _, r := range d.roots {
		d.reservePage(r.address)
	}
	slices.Sort(d.treePages)
	d.treePages = slices.Compact(d.treePages)
}

func (d *disk) treeSector(at int64) bool {
	// A sector and the start of a tree page are always sector-aligned.
	i, found := slices.BinarySearch(d.treePages, at)
	return found || i > 0 && at-d.treePages[i-1] < d.node
}

// Do not discard a valid alternative when only one physical replica
// intersects a superblock. Use the ordinary unavailable-replica evidence.
func excludeSupers(runs []f.Run) {
	for i, r := range runs {
		if r.State != f.Data {
			continue
		}
		for _, at := range superOffsets() {
			if r.Physical < at+superBytes && at < r.Physical+r.Length {
				runs[i] = f.Run{Span: r.Span, State: f.Missing, Reason: fmt.Sprintf(
					"reserved Btrfs superblock on %s at byte %d", r.Member, at)}
				break
			}
		}
	}
}
