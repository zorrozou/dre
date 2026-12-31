package biff

import (
	"unicode/utf16"
	"unicode/utf8"
)

// Only plain shared strings. Character data may cross many Continue
// records and may change from single to double byte units at each seam.
// A new string header must be wholly in one record.
func (d *decoder) strings(b []byte) bool {
	if len(b) < 8 {
		return false
	}
	d.total = le.Uint32(b)
	count := le.Uint32(b[4:])
	if d.total > 0x7fffffff || count > d.total || count > maxStrings {
		return false
	}
	b = b[8:]
	var text []byte
	for i := uint32(0); i < count; i++ {
		if len(b) == 0 {
			tag, next, ok := d.record()
			if !ok || tag != more {
				return false
			}
			b = next
		}
		if len(b) < 3 || b[2] > 1 {
			return false
		}
		n, width := int(le.Uint16(b)), int(b[2])+1
		if n > 32767 {
			return false
		}
		b = b[3:]
		high := false
		var prev uint16
		text = text[:0]
		for n > 0 {
			if len(b) == 0 {
				tag, next, ok := d.record()
				if !ok || tag != more || len(next) < 2 || next[0] > 1 {
					return false
				}
				width = int(next[0]) + 1
				b = next[1:]
			}
			if len(b) < width {
				return false
			}
			u := uint16(b[0])
			if width == 2 {
				u = le.Uint16(b)
			}
			if high != (u >= 0xdc00 && u < 0xe000) {
				return false
			}
			// Compressed characters are low bytes of Unicode units.
			// A surrogate pair may straddle a Continue record.
			if d.query != nil {
				switch {
				case high:
					text = utf8.AppendRune(text, utf16.DecodeRune(rune(prev), rune(u)))
				case u >= 0xd800 && u < 0xdc00:
					prev = u
				default:
					text = utf8.AppendRune(text, rune(u))
				}
			}
			high = u >= 0xd800 && u < 0xdc00
			n--
			b = b[width:]
		}
		if high {
			return false
		}
		if d.query != nil {
			d.query.Shared(text)
		}
	}
	d.stats.Strings = int(count)
	return len(b) == 0
}
