package ext4

import (
	"bytes"
	"context"
	"fmt"
	"sort"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A valid owner pair can be shared by divergent copies. Find one
// committed state in which *all* fixed metadata pages touched by this
// chain agree with the original member. Compare unmodified home bytes,
// never the overlay being constructed. A mix of different commits is
// insufficient, even if every individual page occurs somewhere.
func (d *disk) corroborate(ctx context.Context, h *history, log jbd2.Active) error {
	if log.Pending == 0 || log.Pending != len(log.Index.Transactions) || log.Incomplete {
		return f.ErrCorrupt
	}
	for _, g := range d.groupsData {
		if g.invalid {
			return f.ErrCorrupt
		}
	}
	// Transactions are newest first. For each block, the version at i
	// is current on [previous+1, i]. Count matching intervals with one
	// difference array instead of materializing every possible view.
	matches := make([]int, log.Pending+1)
	next := make(map[int64]int)
	var header, descriptor, bitmap, table bool
	width := (d.ipg*d.inodeSize + d.block - 1) / d.block
	end := d.first + 1 + (d.groups*d.descSize+d.block-1)/d.block
	for i, tx := range log.Index.Transactions {
		if e := ctx.Err(); e != nil {
			return e
		}
		for _, b := range tx.Revoked {
			if d.fixedBlock(int64(b)) {
				return f.ErrCorrupt
			}
		}
		for _, ref := range tx.Blocks {
			b := int64(ref.Target)
			if !d.fixedBlock(b) {
				continue
			}
			if b < d.first {
				return f.ErrCorrupt
			}
			at := sort.Search(len(d.tables), func(k int) bool { return d.tables[k] > b }) - 1
			switch {
			case b == d.first:
				header = true
			case b < end:
				descriptor = true
			case d.reservedBlocks[b]:
				bitmap = true
			case at >= 0 && b-d.tables[at] < width:
				table = true
			}
			home, e := d.read(ctx, b*d.block, d.block)
			if e != nil {
				return e
			}
			copy, _, e := h.read(ctx, ref, d.block)
			if e != nil {
				return e
			}
			if b == d.first {
				off := int64(1024) % d.block
				a, z := home[off:off+1024], copy[off:off+1024]
				if !checkedSuper(z) || !bytes.Equal(fixedGeometry(a), fixedGeometry(z)) {
					return fmt.Errorf("external logged geometry: %w", f.ErrCorrupt)
				}
			}
			if bytes.Equal(home, copy) {
				matches[next[b]]++
				matches[i+1]--
			}
			next[b] = i + 1
		}
	}
	if !header || !descriptor || !bitmap || !table {
		return fmt.Errorf("external metadata witnesses absent: %w", f.ErrCorrupt)
	}
	count := 0
	for i, tx := range log.Index.Transactions {
		count += matches[i]
		if count == len(next) {
			h.source += fmt.Sprintf(", %d original metadata pages match one committed state at %d", count, tx.Sequence)
			return nil
		}
	}
	return fmt.Errorf("no common external metadata checkpoint: %w", f.ErrCorrupt)
}
