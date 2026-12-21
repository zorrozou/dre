package fat

import (
	"fmt"
	"math/bits"
)

func exFilenameHash(units, upcase []uint16) uint16 {
	var h uint16
	for _, v := range units {
		k := upcase[v]
		h = bits.RotateLeft16(h, -1) + (k & 255)
		h = bits.RotateLeft16(h, -1) + (k >> 8)
	}
	return h
}

// The deletion marker is bit 7 in each entry type. Test the retained
// checksum under the original active types without modifying any source.
func exSetSum(group []slot) uint16 {
	var sum uint16
	for i, s := range group {
		for j, ch := range s.b {
			if i == 0 && (j == 2 || j == 3) {
				continue
			}
			if j == 0 {
				ch |= 0x80
			}
			sum = bits.RotateLeft16(sum, -1) + uint16(ch)
		}
	}
	return sum
}

func (ex *extended) decodeGroup(group []slot) (file, string) {
	var n file
	if len(group) < 3 || len(group) > 19 {
		return n, "unsupported secondary entry count"
	}
	b := group[0].b
	stream := group[1].b
	mask := b[0] & 0x80
	if stream[0] != mask|0x40 || stream[1]&^byte(3) != 0 || stream[1]&1 == 0 {
		return n, "invalid stream extension or flags"
	}
	if exSetSum(group) != u16(b, 2) {
		return n, "entry set checksum mismatch"
	}
	n.at = group[0].at
	n.deleted = mask == 0
	n.dir = u16(b, 4)&16 != 0
	n.contiguous = stream[1]&2 != 0
	n.first = uint64(u32(stream, 20))
	n.size = int64(u64(stream, 24))
	n.initialized = int64(u64(stream, 8))
	if n.size < 0 || n.initialized < 0 || n.initialized > n.size ||
		n.size == 0 && (n.first != 0 || n.contiguous) || n.size > 0 && n.first < 2 ||
		n.dir && (n.initialized != n.size || n.size == 0 || n.size > 256<<20) {
		return file{}, "invalid stream data bounds"
	}
	length := int(stream[3])
	if length == 0 || 2+(length+14)/15 != len(group) {
		return file{}, "file name set length mismatch"
	}
	units := make([]uint16, 0, length)
	for _, s := range group[2:] {
		if s.b[0] != mask|0x41 || s.b[1] != 0 {
			return file{}, "invalid file name entry"
		}
		for i := 2; i < 32; i += 2 {
			v := u16(s.b, i)
			if len(units) < length {
				units = append(units, v)
			} else if v != 0 {
				return file{}, "invalid file name padding"
			}
		}
	}
	n.rawName = fmt.Sprintf("entry set checksum %04x, name hash %04x, contiguous %t, initialized %d", u16(b, 2), u16(stream, 4), n.contiguous, n.initialized)
	n.name = longText(units)
	if n.name == "" || len(ex.upcase) != 65536 || exFilenameHash(units, ex.upcase) != u16(stream, 4) {
		n.ambiguous = true
		return n, "unverified file name encoding, up-case table or hash"
	}
	return n, ""
}

func (ex *extended) parseDirectory(entries []slot, add func(file) error, note func(int64, string)) error {
	for i := 0; i < len(entries); {
		start := entries[i]
		i++
		typ := start.b[0]
		if typ != 0x85 && typ != 0x05 {
			if typ&0x80 != 0 && typ&0x20 == 0 && typ != 0x81 && typ != 0x82 && typ != 0x83 {
				note(start.at, "unexpected critical directory entry")
			}
			continue
		}
		count := int(start.b[1])
		if count < 2 || count > 18 || count > len(entries)-i {
			note(start.at, "invalid or unsupported entry set length")
			continue
		}
		// A corrupt entry count must not swallow a subsequent primary.
		intact := true
		for _, s := range entries[i : i+count] {
			if s.b[0]&0x40 == 0 {
				intact = false
				break
			}
		}
		if !intact {
			note(start.at, "incomplete entry set")
			continue
		}
		n, why := ex.decodeGroup(entries[i-1 : i+count])
		i += count
		if why != "" {
			note(start.at, why)
			if n.rawName == "" {
				continue
			}
		}
		if n.deleted && n.dir {
			continue
		}
		if err := add(n); err != nil {
			return err
		}
	}
	return nil
}
