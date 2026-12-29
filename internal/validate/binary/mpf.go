package binary

import (
	"encoding/binary"
	"fmt"

	"github.com/zorrozou/dre/internal/validate"
)

type pictureIndex struct {
	seen   bool
	frames []int64
}

// pictureSizes accepts a restricted CIPA DC-007 MP Index IFD. The first
// image starts at the outer SOI. Other offsets start at the MP endian
// field, not the marker, TIFF directory or previous EOI. The table can
// describe only consecutive, nonoverlapping JPEG members in this view.
func pictureSizes(b []byte, base, limit int64) []int64 {
	if len(b) < 50 || base < 8 || base > limit || int64(len(b)) > limit-base {
		return nil
	}
	var order binary.ByteOrder
	switch string(b[:4]) {
	case "II*\x00":
		order = le
	case "MM\x00*":
		order = be
	default:
		return nil
	}
	u16, u32 := order.Uint16, order.Uint32
	// Three ordered fields and no continuation. Optional directories,
	// dependency graphs and nested indexes require different checks.
	if u32(b[4:]) != 8 || u16(b[8:]) != 3 || u32(b[46:]) != 0 {
		return nil
	}
	version, num, table := b[10:22], b[22:34], b[34:46]
	if u16(version) != 0xb000 || u16(version[2:]) != 7 || u32(version[4:]) != 4 || string(version[8:]) != "0100" ||
		u16(num) != 0xb001 || u16(num[2:]) != 4 || u32(num[4:]) != 1 ||
		u16(table) != 0xb002 || u16(table[2:]) != 7 {
		return nil
	}
	n := int64(u32(num[8:]))
	pos := int64(u32(table[8:]))
	if n < 2 || n > 64 || int64(u32(table[4:])) != n*16 || pos < 50 || pos%2 != 0 || pos > int64(len(b))-16*n {
		return nil
	}
	result := make([]int64, n)
	end := int64(0)
	for i := range result {
		row := b[pos : pos+16]
		pos += 16
		attr := u32(row)
		size, offset := int64(u32(row[4:])), int64(u32(row[8:]))
		// JPEG data format, no reserved or dependency flags, no other
		// individually referenced entries. Image type is descriptive only.
		if attr&0xdf000000 != 0 || u32(row[12:]) != 0 || size < 4 || size > limit-end {
			return nil
		}
		if i == 0 {
			if offset != 0 || size < base+int64(len(b)) {
				return nil
			}
		} else if offset != end-base {
			return nil
		}
		end += size
		result[i] = size
	}
	return result
}

func (w scope) multiJPEG(first validate.Match, mp pictureIndex) ([]validate.Match, error) {
	fallback := func() ([]validate.Match, error) {
		first.Reason += "; primary only, MPF layout unsupported, incomplete or inconsistent"
		return []validate.Match{first}, nil
	}
	if len(mp.frames) < 2 || first.End-w.off != mp.frames[0] {
		return fallback()
	}
	at := first.End
	for _, size := range mp.frames[1:] {
		if e := w.ctx.Err(); e != nil {
			return nil, e
		}
		if size <= 0 || size > w.limit-(at-w.off) {
			return fallback()
		}
		part := scope{ctx: w.ctx, v: w.v, off: at, limit: size, codec: "jpeg"}
		var nested pictureIndex
		member, e := singleJPEG(part, &nested)
		if e != nil {
			return nil, e
		}
		if nested.seen || len(member) != 1 || !member[0].Bounded() || member[0].End != at+size {
			return fallback()
		}
		at += size
	}
	first.Reason += "; primary member of indexed JPEG set"
	outer := validate.Match{Codec: "jpeg-mpf", Result: "structured", End: at, MemberEnd: first.End,
		Reason: fmt.Sprintf("MPF directory and %d contiguous JPEG frame boundaries agree, no pixel decode", len(mp.frames))}
	return []validate.Match{first, outer}, nil
}
