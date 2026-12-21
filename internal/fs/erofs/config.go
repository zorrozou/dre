package erofs

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Configurations follow the fixed superblock in ascending algorithm
// order. Only the documented v0 records used by these codecs are read.
// https://github.com/erofs/erofs-utils/blob/master/include/erofs_fs.h
const (
	algLZ4     = 0
	algDeflate = 2
	algZstd    = 3
	knownMask  = 1<<algLZ4 | 1<<algDeflate | 1<<algZstd
	recordBase = 1152
)

type compression struct {
	algorithms  uint16
	lz4Blocks   uint16
	zstdWindow  int64
	deflateBits byte
}

func (c *compression) parse(mask uint16, raw []byte) bool {
	var next compression
	if mask == 0 || mask&^uint16(knownMask) != 0 {
		return false
	}
	next.algorithms = mask
	if mask&1 != 0 {
		if len(raw) < 16 || u16(raw) != 14 || u16(raw[2:]) != 65535 || !allZero(raw[6:16]) {
			return false
		}
		next.lz4Blocks = u16(raw[4:])
		if next.lz4Blocks == 0 || next.lz4Blocks > 256 {
			return false
		}
		raw = raw[16:]
	}
	if mask&(1<<algDeflate) != 0 {
		// erofs-utils 1.9 emits 0 for libdeflate. Retain this field as
		// evidence. Linux and the Go library both use a 32 KiB decoder.
		if len(raw) < 8 || u16(raw) != 6 || raw[2] > 15 || raw[2] != 0 && raw[2] < 8 || !allZero(raw[3:8]) {
			return false
		}
		next.deflateBits = raw[2]
		raw = raw[8:]
	}
	if mask&(1<<algZstd) != 0 {
		if len(raw) < 8 || u16(raw) != 6 || raw[2] != 0 || raw[3] > 10 || !allZero(raw[4:8]) {
			return false
		}
		next.zstdWindow = 1 << (10 + raw[3])
		raw = raw[8:]
	}
	if len(raw) != 0 {
		return false
	}
	*c = next
	return true
}

func (d *disk) readCompression(ctx context.Context, mask uint16) ([]byte, error) {
	if d.flags&2 == 0 {
		d.compression = compression{algorithms: 1, lz4Blocks: 1}
		return nil, nil
	}
	n := int64(0)
	if mask&1 != 0 {
		n += 16
	}
	if mask&(1<<algDeflate) != 0 {
		n += 8
	}
	if mask&(1<<algZstd) != 0 {
		n += 8
	}
	if d.unit != 4096 || d.flags&1 == 0 || n == 0 || mask&^uint16(knownMask) != 0 {
		return nil, f.ErrCorrupt
	}
	raw, err := d.exact(ctx, recordBase, n)
	if err != nil {
		return nil, err
	}
	if !d.compression.parse(mask, raw) {
		return nil, f.ErrCorrupt
	}
	return raw, nil
}
