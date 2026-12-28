package ext4

import f "github.com/zorrozou/dre/pkg/fsdriver"

var _ f.InodeDetailInspector = Driver{}

func (Driver) SupportsInodeDetails() bool { return true }

// An extra word is present only if the record declares all its bytes.
// Never decode slack, padding or the following inline xattrs as metadata.
func inodeExtraWord(b []byte, at int) *uint32 {
	if at+4 > len(b) {
		return nil
	}
	v := u32(b, at)
	return &v
}
func inodeTime(b []byte, low, extra int) f.InodeTime {
	t := f.InodeTime{Low: u32(b, low), Extra: inodeExtraWord(b, extra), State: "seconds"}
	t.Seconds = int64(int32(t.Low))
	if t.Extra != nil {
		t.Seconds += int64(*t.Extra&3) << 32
		ns := *t.Extra >> 2
		if ns >= 1000000000 {
			t.State = "invalid_fraction"
		} else {
			t.State = "nanoseconds"
			t.Nanoseconds = &ns
		}
	}
	return t
}
func (d *disk) details(b []byte, base *f.InodeFields) *f.InodeDetails {
	a := &f.InodeDetails{Creator: d.creatorOS}
	x := &f.LinuxInode{WideAddress: d.wideAddress, HugeEnabled: d.hugeEnabled}
	a.Linux = x
	a.State = "decoded"
	if len(b) > 128 {
		x.Extra = u16(b, 128)
	}
	b = b[:128+int(x.Extra)]
	x.UID = uint32(u16(b, 2)) | uint32(u16(b, 120))<<16
	x.GID = uint32(u16(b, 24)) | uint32(u16(b, 122))<<16
	x.Project = inodeExtraWord(b, 156)
	x.VersionLow = u32(b, 36)
	x.VersionHigh = inodeExtraWord(b, 152)
	x.AttributeBlock = uint64(u32(b, 104))
	if x.WideAddress {
		x.AttributeBlock |= uint64(u16(b, 118)) << 32
	}
	if d.metadata {
		sum := uint32(u16(b, 124))
		if len(b) >= 132 {
			sum |= uint32(u16(b, 130)) << 16
		}
		x.Checksum = &sum
	}
	x.ATime = inodeTime(b, 8, 140)
	x.CTime = inodeTime(b, 12, 132)
	x.MTime = inodeTime(b, 16, 136)
	if len(b) >= 148 {
		birth := inodeTime(b, 144, 148)
		x.Created = &birth
	}
	for _, t := range []*f.InodeTime{&x.ATime, &x.CTime, &x.MTime, x.Created} {
		if t != nil && t.State == "invalid_fraction" {
			a.State = "partial"
		}
	}
	// The high counter is reserved on filesystems without HUGE_FILE.
	huge := base.Flags&0x40000 != 0
	if huge && !x.HugeEnabled {
		x.UsageState = "feature_conflict"
		a.State = "partial"
		return a
	}
	x.UsageState = "decoded"
	u := &f.InodeUsage{Count: uint64(base.BlocksLow), Unit: "sector_512"}
	x.Usage = u
	if x.HugeEnabled {
		u.Count |= uint64(u16(b, 116)) << 32
	}
	unit := uint64(512)
	if huge {
		unit = uint64(d.block)
		u.Unit = "filesystem_block"
	}
	// At most 48 counter bits and 64 KiB per unit, bounded by decodeState.
	u.Bytes = u.Count * unit
	return a
}
