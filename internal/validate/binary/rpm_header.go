package binary

import (
	"bytes"
	"context"
)

const RPMMagic = "\xed\xab\xee\xdb"
const rpmIndexMagic = "\x8e\xad\xe8\x01\x00\x00\x00\x00"

type rpmValue struct {
	kind, count uint32
	raw         []byte
}
type rpmSection struct {
	raw  []byte
	tags map[uint32]rpmValue
}

func RPMHeader(p []byte) bool {
	return len(p) >= 6 && string(p[:4]) == RPMMagic && (p[4] == 3 || p[4] == 4) && p[5] == 0
}

// Values must fit entirely in the immutable area. Advancing through each
// field in storage order bounds the total string work by the section size.
func rpmField(p []byte, kind, n uint32, at int64) (int64, bool) {
	if n == 0 || at < 0 || at >= int64(len(p)) {
		return 0, false
	}
	var width int64
	switch kind {
	case 1, 2, 7:
		width = 1
	case 3:
		width = 2
	case 4:
		width = 4
	case 5:
		width = 8
	case 6, 8, 9:
		if kind == 6 && n != 1 || n > 1<<20 {
			return 0, false
		}
		cur := at
		for i := uint32(0); i < n; i++ {
			pos := bytes.IndexByte(p[cur:], 0)
			if pos < 0 {
				return 0, false
			}
			cur += int64(pos + 1)
		}
		return cur, true
	default:
		return 0, false
	}
	end := at + width*int64(n)
	return end, at%width == 0 && end <= int64(len(p))
}

// The first entry points to the 16-byte region trailer. Its offset in
// that trailer is the negative index size. The rest of the tags increase
// strictly and cannot overlap one another or the trailer.
func rpmIndex(ctx context.Context, raw []byte, count int64, region uint32) (rpmSection, error) {
	var none rpmSection
	if count < 2 || count > 65536 || int64(len(raw)) < 32+16*count {
		return none, nil
	}
	data := raw[16+count*16:]
	last := int64(len(data) - 16)
	first, tail := raw[16:32], data[last:]
	if be.Uint32(first) != region || be.Uint32(first[4:]) != 7 || int64(be.Uint32(first[8:])) != last || be.Uint32(first[12:]) != 16 ||
		!bytes.Equal(first[:8], tail[:8]) || int64(int32(be.Uint32(tail[8:]))) != -16*count || be.Uint32(tail[12:]) != 16 {
		return none, nil
	}
	tags := make(map[uint32]rpmValue)
	var prev uint32
	var end int64
	for i := int64(1); i < count; i++ {
		if e := ctx.Err(); e != nil {
			return none, e
		}
		row := raw[16+16*i : 32+16*i]
		tag, kind, at, n := be.Uint32(row), be.Uint32(row[4:]), int64(be.Uint32(row[8:])), be.Uint32(row[12:])
		if tag <= prev || tag <= region || at < end || at >= last || at-end > 7 || !allZero(data[end:at]) {
			return none, nil
		}
		next, ok := rpmField(data[:last], kind, n, at)
		if !ok {
			return none, nil
		}
		tags[tag] = rpmValue{kind, n, data[at:next]}
		end, prev = next, tag
	}
	if end != last {
		return none, nil
	}
	return rpmSection{raw, tags}, nil
}

func (s scope) rpmSection(at int64, region uint32) (rpmSection, string, error) {
	var none rpmSection
	header, ok, e := s.read(at, 16)
	if e != nil || !ok {
		return none, "unbounded", e
	}
	count, size := int64(be.Uint32(header[8:])), int64(be.Uint32(header[12:]))
	if string(header[:8]) != rpmIndexMagic || size < 16 || count < 2 {
		return none, "failed", nil
	}
	total := 16 + 16*count + size
	if count > 65536 || total > 16<<20 {
		return none, "unbounded", nil
	}
	raw, ok, e := s.read(at, total)
	if e != nil || !ok {
		return none, "unbounded", e
	}
	part, e := rpmIndex(s.ctx, raw, count, region)
	if e != nil || part.raw == nil {
		return none, "failed", e
	}
	return part, "", nil
}

func (r rpmSection) number(tag, kind uint32) (uint64, bool) {
	v, ok := r.tags[tag]
	if !ok || v.count != 1 || v.kind != kind {
		return 0, false
	}
	if kind == 4 {
		return uint64(be.Uint32(v.raw)), true
	}
	return be.Uint64(v.raw), true
}
func (r rpmSection) text(tag uint32) string {
	v := r.tags[tag]
	if v.kind != 6 || v.count != 1 || len(v.raw) > 4096 {
		return ""
	}
	return string(v.raw[:len(v.raw)-1])
}
