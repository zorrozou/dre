package fat

import (
	"fmt"
	"github.com/zorrozou/dre/pkg/names"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type slot struct {
	at int64
	b  []byte
}

func fatName(name string) bool {
	if name == "" || name == "." || name == ".." || !f.ValidText(name, 1020) || strings.ContainsAny(name, "\"*/:<>?\\|\x00\uffff") || strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		return false
	}
	for _, r := range name {
		if r < 32 {
			return false
		}
	}
	return true
}
func longText(units []uint16) string {
	if len(units) == 0 || len(units) > 255 {
		return ""
	}
	name, ok := names.UTF16(units)
	if !ok || !fatName(name) {
		return ""
	}
	return name
}

// The OEM code page is not encoded in the BPB. Keep the short name as raw
// evidence when it cannot be rendered safely as ASCII.
func shortName(b []byte) string {
	if b[0] == 0xe5 || b[0] == 0x05 {
		return ""
	}
	base := strings.TrimRight(string(b[:8]), " ")
	suffix := strings.TrimRight(string(b[8:11]), " ")
	if base == "" {
		return ""
	}
	for _, part := range []string{base, suffix} {
		if strings.ContainsAny(part, "+,.;=[]") {
			return ""
		}
		for _, v := range []byte(part) {
			if v < 33 || v > 126 {
				return ""
			}
		}
	}
	if b[12]&8 != 0 {
		base = strings.ToLower(base)
	}
	if b[12]&16 != 0 {
		suffix = strings.ToLower(suffix)
	}
	if suffix != "" {
		base += "." + suffix
	}
	if !fatName(base) {
		return ""
	}
	return base
}
func checksum(b []byte) byte {
	var sum byte
	for _, v := range b[:11] {
		sum = (sum>>1 | sum<<7) + v
	}
	return sum
}

// Inactive entries have lost the ordinal and short-name lead byte. Retain
// the adjacent UTF-16 text only as a hint; never prove a deleted pathname.
func longName(slots []slot, b []byte) string {
	if len(slots) == 0 || len(slots) > 20 {
		return ""
	}
	deleted := b[0] == 0xe5
	expected := checksum(b)
	if deleted {
		expected = slots[0].b[13]
	}
	var units []uint16
	ended := false
	for i := 0; i < len(slots); i++ {
		s := slots[len(slots)-i-1].b
		seq := byte(i + 1)
		if i == len(slots)-1 {
			seq |= 0x40
		}
		if deleted {
			seq = 0xe5
		}
		if s[0] != seq || s[11] != 0xf || s[12] != 0 || s[13] != expected || u16(s, 26) != 0 {
			return ""
		}
		for _, j := range [...]int{1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30} {
			u := u16(s, j)
			switch {
			case ended:
				if u != 0xffff {
					return ""
				}
			case u == 0:
				if i != len(slots)-1 || len(units) == i*13 {
					return ""
				}
				ended = true
			case u == 0xffff:
				return ""
			default:
				units = append(units, u)
			}
		}
	}
	return longText(units)
}
func (d *volume) parseDirectory(slots []slot, add func(file) error, note func(int64, string)) error {
	if d.ex != nil {
		return d.ex.parseDirectory(slots, add, note)
	}
	var previous []slot
	for _, s := range slots {
		b := s.b
		if b[0] == 0 {
			break
		}
		attr := b[11]
		if attr == 0xf {
			if b[0] != 0xe5 && b[0]&0x40 != 0 {
				previous = nil
			}
			if len(previous) < 21 {
				previous = append(previous, s)
			}
			continue
		}
		long := longName(previous, b)
		had := len(previous) > 0
		previous = nil
		if attr&8 != 0 || string(b[:11]) == ".          " || string(b[:11]) == "..         " {
			continue
		}
		if attr&0xc0 != 0 || b[0] < 32 && b[0] != 5 {
			note(s.at, "invalid short entry attributes or name")
			continue
		}
		removed := b[0] == 0xe5
		if removed && attr&16 != 0 {
			continue
		}
		short := shortName(b)
		n := file{at: s.at, name: long, alias: short, dir: attr&16 != 0, deleted: removed, size: int64(u32(b, 28)), first: uint64(u16(b, 26)), rawName: fmt.Sprintf("short bytes %x", b[:11])}
		if n.name == "" {
			n.name = n.alias
			n.alias = ""
		}
		if had && long == "" && !removed {
			note(s.at, "long name set rejected; short alias considered independently")
		}
		if n.name == "" && !removed {
			note(s.at, "no unambiguous display name")
		}
		if d.bits == 32 {
			n.first |= uint64(u16(b, 20)) << 16
		}
		n.initialized = n.size
		if n.dir && n.size != 0 || n.first == 0 && n.size != 0 {
			note(s.at, "inconsistent start cluster or directory length")
			continue
		}
		if err := add(n); err != nil {
			return err
		}
	}
	return nil
}
