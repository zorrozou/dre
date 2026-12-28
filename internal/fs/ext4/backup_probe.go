package ext4

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.BackupProber = Driver{}

// Inspect only the exact volume origin authorized by the caller. A journal
// can contain an intact copy of a superblock; its address is not its slot.
func (Driver) ProbeBackups(ctx context.Context, v f.Volume, emit func(f.BackupHeader) error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if emit == nil {
		return f.ErrRange
	}
	m, e := v.Single()
	if e != nil {
		return e
	}
	if m.Size < 2048 {
		return nil
	}
	plan := f.PagePlan{Sizes: []int64{1024}, Marker: []byte{0x53, 0xef}, Offset: 56, MaxHits: 1 << 20}
	_, e = f.WalkPages(ctx, m.View, f.Span{Length: m.Size}, plan, func(p f.PageCandidate) error {
		b := p.Bytes
		if p.Offset < 1024 || !checkedSuper(b) {
			return nil
		}
		g, h, e := decodeSuper(b, m.Size)
		if e != nil {
			return e
		}
		if h.Unsupported != "" || !h.Matched || g.groups > 65536 || g.id == "00000000000000000000000000000000" ||
			u32(b, 28) != u32(b, 24) || u32(b, 36) != uint32(g.bpg) {
			return nil
		}
		slot := int64(u16(b, 90))
		if slot == 0 {
			if p.Offset != 1024 {
				return nil
			}
		} else if !backupGroup(slot, g, b) || p.Offset != (g.first+slot*g.bpg)*g.block {
			return nil
		}
		if u32(b, 92)&0x200 != 0 {
			a, z := int64(u32(b, 0x24c)), int64(u32(b, 0x250))
			if a >= g.groups || z >= g.groups || a != 0 && a == z {
				return nil
			}
		}
		return emit(f.BackupHeader{VolumeID: g.id, BlockSize: g.block, Size: g.blocks * g.block, Offset: p.Offset, Slot: uint64(slot), Page: b, Stable: fixedGeometry(b),
			Fields: map[string]uint64{"blocks_count": uint64(g.blocks), "first_data_block": uint64(g.first), "blocks_per_group": uint64(g.bpg),
				"groups": uint64(g.groups), "inodes_count": uint64(g.inodes), "inodes_per_group": uint64(g.ipg), "inode_size": uint64(g.inodeSize),
				"descriptor_size": uint64(g.descSize), "journal_inode": uint64(g.journalInode),
				"cluster_size": uint64(g.block), "feature_compat": uint64(u32(b, 92)), "feature_incompat": uint64(u32(b, 96)), "feature_ro_compat": uint64(u32(b, 100))}})
	})
	return e
}
