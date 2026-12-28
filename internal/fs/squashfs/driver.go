// Package squashfs enumerates regular files reachable from the committed
// root in a v4 image. It has no mount, subprocess or host path dependency.
package squashfs

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Driver struct{}

func (Driver) Spec() f.Spec { return f.Spec{Name: "squashfs", Version: "5"} }
func (Driver) Features() f.Features {
	return f.Features{Live: true, Codecs: []string{"lz4", "lzo1x", "xz", "zlib", "zstd"}}
}

var le = binary.LittleEndian

func u16(b []byte, at int) uint16 { return le.Uint16(b[at:]) }
func u32(b []byte, at int) uint32 { return le.Uint32(b[at:]) }
func i64(b []byte, at int) int64  { return int64(le.Uint64(b[at:])) }

const (
	superSize = 96
	pageSize  = 8192
	noFrag    = ^uint32(0)
	maxNodes  = 131072
	maxPages  = 65536
)

type disk struct {
	xzDictionary                                        int64
	codec                                               string
	m                                                   f.Member
	id                                                  string
	block, used, data, inodes, dirs, frags, export, ids int64
	root                                                uint64
	count, fragments                                    uint32
	idCount                                             uint16
	cache                                               *f.PageReader
	inodeTable, dirTable, fragTable, lookup             table
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	p := f.Probe{Reason: "no valid SquashFS 4.0 superblock"}
	m, e := v.Single()
	if e != nil {
		return nil, p, e
	}
	if m.Size < superSize {
		return nil, p, nil
	}
	b, ok, e := f.Exact(ctx, m.View, 0, superSize)
	if e != nil || !ok || string(b[:4]) != "hsqs" || u16(b, 28) != 4 || u16(b, 30) != 0 {
		return nil, p, e
	}
	d := &disk{
		m: m, count: u32(b, 4), block: int64(u32(b, 12)), fragments: u32(b, 16),
		idCount: u16(b, 26), root: le.Uint64(b[32:]), used: i64(b, 40), ids: i64(b, 48),
		inodes: i64(b, 64), dirs: i64(b, 72), frags: i64(b, 80), export: i64(b, 88), data: superSize,
	}
	log, flags := u16(b, 22), u16(b, 24)
	if d.count == 0 || d.idCount == 0 || log < 12 || log > 20 || d.block != 1<<log || d.used < superSize || d.used > m.Size ||
		d.inodes < superSize || d.dirs <= d.inodes || d.ids < d.dirs || d.ids > d.used-8 ||
		d.root>>16 >= uint64(d.dirs-d.inodes) || uint16(d.root) >= pageSize ||
		d.fragments > d.count || d.fragments > 0 && (flags&16 != 0 || d.frags <= d.dirs || d.frags > d.ids-8) ||
		(d.export != -1) != (flags&128 != 0) || d.export != -1 && (d.export <= d.dirs || d.export > d.ids-8) {
		return nil, p, nil
	}
	// The compressor options precede all file bytes. The length includes
	// neither the two-byte metadata header nor any subsequent payload.
	codec := u16(b, 20)
	d.codec = "zlib"
	switch codec {
	case 3:
		d.codec = "lzo1x"
	case 4:
		d.codec = "xz"
	case 5:
		d.codec = "lz4"
	case 6:
		d.codec = "zstd"
	}
	var options []byte
	if flags&1024 != 0 {
		h, ok, e := f.Exact(ctx, m.View, d.data, 2)
		if e != nil || !ok {
			return nil, p, e
		}
		n := int64(u16(h, 0) & 0x7fff)
		if n == 0 || n > pageSize || d.data+2+n > d.inodes {
			return nil, p, nil
		}
		if codec == 3 || codec == 4 || codec == 5 || codec == 6 {
			expected := int64(8)
			if codec == 6 {
				expected = 4
			}
			if n != expected || u16(h, 0)&0x8000 == 0 {
				return nil, p, nil
			}
			options, ok, e = f.Exact(ctx, m.View, d.data+2, n)
			if e != nil || !ok {
				return nil, p, e
			}
		}
		d.data += 2 + n
	}
	digest := sha256.Sum256(append(b, options...))
	d.id = fmt.Sprintf("squashfs-%x", digest[:])
	p = f.Probe{Matched: true, VolumeID: d.id, BlockSize: d.block, Reason: "SquashFS 4.0 superblock, bounded tables and root reference"}
	if codec == 5 && (len(options) != 8 || u32(options, 0) != 1 || u32(options, 4) > 1) {
		p.Unsupported = "SquashFS LZ4 requires version 1 compressor options"
	} else if codec == 3 && !lzoOptions(options) {
		p.Unsupported = "unsupported SquashFS LZO encoder options"
	} else if codec == 4 {
		d.xzDictionary = xzOptions(options, d.block)
		if d.xzDictionary == 0 {
			p.Unsupported = "unsupported SquashFS XZ compressor options"
		}
	} else if codec == 6 && !zstdOptions(options) {
		p.Unsupported = "unsupported SquashFS Zstandard encoder options"
	} else if codec != 1 && codec != 3 && codec != 5 && codec != 6 {
		p.Unsupported = fmt.Sprintf("SquashFS compressor %d unavailable", codec)
	}
	if p.Unsupported == "" && flags&^uint16(0xfff) != 0 {
		p.Unsupported = "unknown SquashFS flags"
	}
	return d, p, nil
}

// A non-default XZ dictionary is at least 8 KiB. The options also
// enumerate BCJ encoder choices, not the actual filter of each block.
// https://github.com/plougher/squashfs-tools/blob/master/squashfs-tools/xz_wrapper.c
func xzOptions(raw []byte, block int64) int64 {
	if len(raw) == 0 {
		return max(block, pageSize)
	}
	if len(raw) != 8 || u32(raw, 4)&^uint32(0xff) != 0 {
		return 0
	}
	n := int64(u32(raw, 0))
	if n < 4096 || n > block || n < pageSize && n != block {
		return 0
	}
	unit := n & -n
	if n != unit && n != 3*unit {
		return 0
	}
	return max(n, pageSize)
}

// mksquashfs omits the default level, and records non-default levels
// as one signed little-endian word. Match squashfs-tools 4.7.5.
// https://github.com/plougher/squashfs-tools/blob/master/squashfs-tools/zstd_wrapper.c
func zstdOptions(raw []byte) bool {
	if len(raw) == 0 {
		return true
	}
	if len(raw) != 4 {
		return false
	}
	level := int32(u32(raw, 0))
	return level >= -131072 && level != 0 && level <= 22
}

// The same bound applies to metadata, data blocks and fragments.
// https://github.com/torvalds/linux/blob/master/fs/squashfs/zstd_wrapper.c
func (d *disk) window() int64 {
	if d.codec == "xz" {
		return d.xzDictionary
	}
	if d.codec == "zstd" {
		return max(d.block, pageSize)
	}
	return 0
}

// mksquashfs omits the options for LZO1X-999 at its default level.
// Four faster encoders carry a zero in the unused level field.
// https://github.com/plougher/squashfs-tools/blob/master/squashfs-tools/lzo_wrapper.c
func lzoOptions(raw []byte) bool {
	if len(raw) == 0 {
		return true
	}
	if len(raw) != 8 {
		return false
	}
	method, level := u32(raw, 0), u32(raw, 4)
	return method < 4 && level == 0 || method == 4 && level >= 1 && level <= 9
}

func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, current, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || current != p || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	d.cache, e = f.NewPageReader(v, f.PageLimits{Units: maxPages, Expansion: 512 << 20, Retain: 16 << 20})
	if e != nil {
		return nil, e
	}
	s := &scanner{disk: d}
	if e = d.tables(ctx); e == nil {
		e = s.walk(ctx)
	}
	if e != nil {
		if !damaged(e) {
			return nil, e
		}
		s.note(d.root, "index or root unreadable")
	}
	return s, nil
}
func damaged(e error) bool { return errors.Is(e, f.ErrCorrupt) || errors.Is(e, f.ErrGap) }
func (d *disk) exact(ctx context.Context, at, n int64) ([]byte, error) {
	if at < 0 || n <= 0 || at > d.used-n {
		return nil, f.ErrCorrupt
	}
	b, ok, e := f.Exact(ctx, d.m.View, at, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}
