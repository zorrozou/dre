package xfs

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Only v4-released-names can expose this weaker class. Do not promote
// the ordinary recovery methods, map queries or extra member roles.
type v4ReleasedNames struct{ cfg Driver }

var _ f.MultiDevice = v4ReleasedNames{}

func (v4ReleasedNames) ValidateMembers(a []f.Slot) error {
	if len(a) != 1 || a[0].Role != "data" || a[0].ID != "data" || a[0].Size <= 0 || a[0].Missing {
		return f.ErrRange
	}
	return nil
}

var _ f.UntrackedDirectoryMethod = v4ReleasedNames{}

func (m v4ReleasedNames) Spec() f.Spec { return m.cfg.Spec() }
func (m v4ReleasedNames) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	return m.cfg.Probe(ctx, v)
}
func (v4ReleasedNames) Open(ctx context.Context, _ f.Volume, _ f.Probe) (f.Scanner, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return nil, f.ErrRange
}
func (v4ReleasedNames) UntrackedDirectoryNames() bool { return true }
func (m v4ReleasedNames) DirectoryInspector() f.DirectoryInspector {
	if (survivingDriver{m.cfg}).DirectoryInspector() == nil {
		return nil
	}
	return v4DirectoryInspector{cfg: m.cfg, untracked: true}
}

// A removed inode chunk can leave a unique stale hash and a matching
// name in a current directory. Without a slot in the inode tree we do
// not know that this was an inode at all. Only report the hypothetical
// address when its entire block is now independently confirmed free.
// This is arithmetic on already verified indexes; do not read this address.
func (d *disk) untrackedV4Record(n uint64) *f.Span {
	if d == nil || !d.v4 || n == 0 || d.block < 512 || d.block > 65536 || !pow2(d.block) || d.agblocks < 1 || d.ags != int64(len(d.groups)) ||
		d.inodeSize < 256 || d.inodeSize > d.block || !pow2(d.inodeSize) || d.inopb != d.block/d.inodeSize ||
		d.inobits > 8 || d.inopb != 1<<d.inobits || d.agbits > 32 || d.inobits+d.agbits > 32 {
		return nil
	}
	at, e := d.inodeOffset(n)
	if e != nil {
		return nil
	}
	id := n >> (d.agbits + d.inobits)
	if id >= uint64(len(d.groups)) {
		return nil
	}
	a := &d.groups[id]
	if !a.filesOK || !a.spaceOK {
		return nil
	}
	if present, free := d.slot(n); present || free {
		return nil
	}
	start := at/d.block - int64(id)*d.agblocks
	if start <= 0 || start >= d.agSize(int64(id)) {
		return nil
	}
	if _, reserved := a.boundary(start, start+1); reserved {
		return nil
	}
	if free, e := a.unused(start); e != nil || !free {
		return nil
	}
	return &f.Span{Offset: at, Length: d.inodeSize}
}
