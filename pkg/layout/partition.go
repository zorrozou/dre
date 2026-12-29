// Package layout builds read-only storage views on already authorized sources.
// Recovery jobs should use dre.Request.Partition to bind selection to a plan.
package layout

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/partition"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type (
	Inventory       = c.Layout
	Table           = c.PartitionTable
	MemberDisk      = c.MemberDisk
	MemberPartition = c.MemberPartition
	Partition       = c.Partition
)

// Inspect returns primary, backup and conflicting layouts without selecting a
// partition. Pass sector=0 for GPT detection and the legacy 512-byte MBR default.
func Inspect(ctx context.Context, v f.View, sector int64) (Inventory, error) {
	return partition.Inspect(ctx, v, sector, 0)
}

// OpenPartition returns a zero-based view of the available prefix. The caller
// must inspect status and declared length. Conflicts never produce a view.
func OpenPartition(ctx context.Context, v f.View, sector int64, number int) (f.View, Inventory, error) {
	if number < 1 {
		return nil, Inventory{}, f.ErrRange
	}
	inv, e := partition.Inspect(ctx, v, sector, number)
	if e != nil {
		return nil, inv, e
	}
	if inv.Selected == nil {
		return nil, inv, f.ErrGap
	}
	part, e := partition.Narrow(v, *inv.Selected)
	if e != nil {
		return nil, inv, e
	}
	result, e := f.Slice(part, part.Descriptor().ID+"-relative", part.Descriptor().Read)
	return result, inv, e
}
