package binary

import (
	"context"
	"hash/crc32"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const InnoMagic = "\x00\x08"
const innoMaxPages = 1 << 20

var innoCRC = crc32.MakeTable(crc32.Castagnoli)

type innoSpace struct {
	id, count, limit, width, extent uint32
}

func innoGeometry(b []byte) (innoSpace, bool) {
	var s innoSpace
	// The probe begins at FIL_PAGE_TYPE, 24 bytes into the file.
	if len(b) < 34 || string(b[:2]) != InnoMagic {
		return s, false
	}
	s.id = be.Uint32(b[10:])
	s.count = be.Uint32(b[22:])
	s.limit = be.Uint32(b[26:])
	flags := be.Uint32(b[30:])
	if s.id == 0 || s.id == 0xffffffff || s.id != be.Uint32(b[14:]) || s.count < 4 {
		return s, false
	}
	// Ordinary, uncompressed, unencrypted file-per-table layout only.
	const allowed = 1 | (1 << 5) | (15 << 6) | (1 << 10) | (1 << 14)
	if flags & ^uint32(allowed) != 0 || flags&(1<<5) != 0 && flags&1 == 0 {
		return s, false
	}
	code := (flags >> 6) & 15
	switch code {
	case 0:
		s.width = 16384
	case 3, 4, 5, 6, 7:
		s.width = 512 << code
	default:
		return s, false
	}
	s.extent = max(64, (1<<20)/s.width)
	if s.limit < s.extent || s.limit%s.extent != 0 || s.limit > max(s.extent, s.count) {
		return s, false
	}
	return s, true
}

func InnoHeader(b []byte) bool {
	_, ok := innoGeometry(b)
	return ok
}

// File space headers and subsequent descriptor pages cover groups of
// width pages. For the initialized extents, bit 0 of each pair is free.
// https://github.com/mysql/mysql-server/blob/8.4/storage/innobase/include/fsp0fsp.h
func (s innoSpace) free(descriptor []byte, num uint32) (bool, bool) {
	if num >= s.limit {
		return true, true
	}
	index := num % s.width
	row := 150 + (index/s.extent)*(24+s.extent/4)
	slot := index % s.extent
	at := row + 24 + slot/4
	if int(at) >= len(descriptor)-8 {
		return false, false
	}
	state := be.Uint32(descriptor[row+20:])
	mask := byte(1 << (2 * (slot % 4)))
	free := descriptor[at]&mask != 0
	if state < 1 || state > 5 || state == 1 && !free || state == 3 && free {
		return false, false
	}
	return free, true
}

func (s innoSpace) validPage(b []byte, num uint32) bool {
	if be.Uint32(b[4:]) != num || be.Uint32(b[34:]) != s.id || be.Uint32(b[20:]) != be.Uint32(b[len(b)-4:]) {
		return false
	}
	// The standard InnoDB CRC mode covers two disjoint parts of a page.
	// Compare the repeated checksum fields separately from the LSN tail.
	value := crc32.Checksum(b[4:26], innoCRC) ^ crc32.Checksum(b[38:len(b)-8], innoCRC)
	return be.Uint32(b) == value && be.Uint32(b[len(b)-8:]) == value
}

func (s innoSpace) role(num uint32, kind uint16) bool {
	switch {
	case num == 0:
		return kind == 8
	case num%s.width == 0:
		return kind == 9
	case num%s.width == 1:
		return kind == 5
	case num == 2:
		return kind == 3
	}
	switch kind {
	case 0, 3, 10, 18, 22, 23, 24, 17853, 17854, 17855:
		return true
	}
	return false
}

// InnoDB checks contiguous tablespace images. A page number is relative
// to this tablespace, not a physical block number on the input device.
func InnoDB(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "innodb")
	if e != nil {
		return nil, e
	}
	first, ok, e := s.read(0, 58)
	if e != nil || !ok || be.Uint32(first[4:]) != 0 {
		return nil, e
	}
	space, ok := innoGeometry(first[24:])
	if !ok {
		return nil, nil
	}
	var descriptor []byte
	var pos int64
	width := int64(space.width)
	hasIndex := false
	stop := func(why string) ([]validate.Match, error) {
		if pos < 3*width {
			return s.result(58, "unbounded", why)
		}
		return s.result(pos, "prefix", why+"; only preceding whole InnoDB pages")
	}
	for i := uint32(0); i < space.count; i++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if i == innoMaxPages {
			return stop("InnoDB page limit reached")
		}
		if width > s.limit-pos {
			return stop("InnoDB space exceeds the authorized record range")
		}
		b, ok, e := s.read(pos, width)
		if e != nil {
			return nil, e
		}
		if !ok {
			return stop("missing InnoDB page bytes")
		}
		if i%space.width == 0 {
			descriptor = b
		}
		free, ok := space.free(descriptor, i)
		if !ok {
			return stop("inconsistent InnoDB extent descriptor")
		}
		if (i < 3 || i < space.limit && i%space.width < 2) && free {
			return stop("unallocated InnoDB metadata page")
		}
		if allZero(b) {
			if !free {
				return stop("zero page in an allocated InnoDB slot")
			}
		} else {
			kind := be.Uint16(b[24:])
			if i >= space.limit || !space.role(i, kind) || !space.validPage(b, i) {
				return stop("InnoDB page identity, role, LSN or checksum mismatch")
			}
			if !free && kind == 17855 {
				hasIndex = true
			}
		}
		pos += width
	}
	if !hasIndex {
		return s.result(58, "unbounded", "no allocated InnoDB index page")
	}
	return s.result(pos, "passed", "InnoDB nonzero pages match CRC32C; zero pages backed by free or uninitialized slots; no row validation")
}
