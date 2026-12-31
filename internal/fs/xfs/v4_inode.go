package xfs

import (
	"bytes"
	"encoding/binary"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A V2 inode lacks both the V3 owner and the on-disk LSN. Retain a
// normalized copy of its entire logged core. The next-unlinked word
// belongs only to the 100-byte disk format, not to the 96-byte log item.
func decodeV2(b []byte, n uint64, o binary.ByteOrder) (inode, error) {
	if len(b) < 96 || o.Uint16(b) != 0x494e || b[4] != 2 || o.Uint16(b[90:])&1 != 0 {
		return inode{}, f.ErrCorrupt
	}
	in := inode{number: n, mode: o.Uint16(b[2:]) & 0xf000, format: b[5], links: o.Uint32(b[16:]), gen: o.Uint32(b[92:]), size: int64(o.Uint64(b[56:])), count: uint64(o.Uint32(b[76:])), v2core: bytes.Clone(b[:96])}
	if in.size < 0 || in.size > 1<<54 || in.count > 1<<20 {
		return inode{}, f.ErrRange
	}
	// Convert Linux's format-1 log fields to disk order, retaining all
	// padding, fork metadata, flags, ownership, times and sizes.
	if o == le {
		for _, i := range []int{0, 2, 6, 20, 22, 30, 80, 88, 90} {
			be.PutUint16(in.v2core[i:], le.Uint16(b[i:]))
		}
		for _, i := range []int{8, 12, 16, 32, 36, 40, 44, 48, 52, 72, 76, 84, 92} {
			be.PutUint32(in.v2core[i:], le.Uint32(b[i:]))
		}
		for _, i := range []int{56, 64} {
			be.PutUint64(in.v2core[i:], le.Uint64(b[i:]))
		}
	}
	return in, nil
}

func sameV4Core(a, b []byte) bool {
	return len(a) == 96 && len(b) == 96 && bytes.Equal(a[:30], b[:30]) && bytes.Equal(a[32:], b[32:]) && int(u16(a, 30)) == int(u16(b, 30))+1
}

// Match the terminal record for the exact slot. For a V2 inode the
// flush counter on disk must be one flush ahead of this record. Do not
// infer equality across a wrap or borrow fork bytes from another record.
func (d *disk) v4Terminal(in inode) (inode, error) {
	versions := d.v4History[in.number]
	if len(versions) == 0 {
		return inode{}, f.ErrGap
	}
	last := versions[0]
	a, b := in.v2core, last.v2core
	if last.number != in.number || last.lsn == 0 || !sameV4Core(a, b) {
		return inode{}, f.ErrCorrupt
	}
	if len(versions) > 1 && versions[1].lsn >= last.lsn {
		return inode{}, f.ErrCorrupt
	}
	var size int64
	switch in.mode {
	case 0:
		if in.links != 0 || in.size != 0 || in.count != 0 || in.format != extents || len(last.body) != 0 {
			return inode{}, f.ErrCorrupt
		}
	case regular:
		if in.format != extents {
			return inode{}, f.ErrCorrupt
		}
		size = int64(in.count) * 16
	case directory:
		if in.format == extents && d.v4OwnerSB != nil && !d.v4Guard && d.cleanEndpoint && in.count == 1 && in.size == d.dirBlock && len(last.body) == 16 {
			size = 16
			break
		}
		if in.format != local || in.count != 0 {
			return inode{}, f.ErrCorrupt
		}
		size = in.size
	default:
		return inode{}, f.ErrGap
	}
	if size < 0 || size > int64(len(in.body)) || size > int64(len(last.body)) || !bytes.Equal(in.body[:size], last.body[:size]) {
		return inode{}, f.ErrCorrupt
	}
	// This is the matched log position. It is not a field of a V2 inode.
	in.lsn = last.lsn
	return in, nil
}
