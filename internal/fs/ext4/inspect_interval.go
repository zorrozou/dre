package ext4

import (
	"bytes"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Check every commit between the two directory versions. The journal
// index has already established a single checksum-verified chain. Even
// another inode in the same table may change without touching this one.
// A missing or revoked version must not be filled from the current disk.
func (l *directoryLog) interval(in inode, root uint64, live, dead uint64) error {
	if dead <= live || dead-live > 17 {
		return f.ErrGap
	}
	if dead == live+1 {
		return nil
	}
	d := l.d
	no := int64(in.num) - 1
	gi, idx := no/d.ipg, no%d.ipg
	table := uint64(d.groupsData[gi].table + idx*d.inodeSize/d.block)
	offset := idx * d.inodeSize % d.block
	if root < uint64(d.first) || root >= uint64(d.blocks) {
		return f.ErrCorrupt
	}
	bit := int64(root) - d.first
	group, index := bit/d.bpg, bit%d.bpg
	for rank := live; rank < dead; rank++ {
		if e := l.ctx.Err(); e != nil {
			return e
		}
		bits, e := l.reader.allocationBitmap(l.ctx, group, rank, false, false)
		if e != nil {
			return e
		}
		if bits[index/8]&(1<<uint(index%8)) == 0 {
			return f.ErrCorrupt
		}
		if rank == live {
			continue
		}
		bits, e = l.reader.bitmap(l.ctx, gi, rank, false)
		if e != nil {
			return e
		}
		if bits[idx/8]&(1<<uint(idx%8)) == 0 {
			return f.ErrCorrupt
		}
		raw, _, rec, e := l.reader.page(l.ctx, table, rank)
		if e != nil {
			return e
		}
		if rec.Order < live || rec.Value.Escaped || !bytes.Equal(in.bytes, raw[offset:offset+d.inodeSize]) {
			return f.ErrCorrupt
		}
		_, _, version, e := l.reader.page(l.ctx, root, rank)
		if e != nil {
			return e
		}
		if version.Order != live || version.Value.Escaped {
			return f.ErrGap
		}
	}
	return nil
}
