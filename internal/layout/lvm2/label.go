package lvm2

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"math"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
)

var badLabel = errors.New("invalid LVM2 PV label or range")
var badArea = errors.New("invalid LVM2 metadata header")
var le = binary.LittleEndian

// LVM2 uses the reflected IEEE table with its own initial register and
// no final complement. Go's Update complements both input and output.
func checksum(p []byte) uint32 {
	const initial uint32 = 0xf597a6cf
	return ^crc32.Update(^initial, crc32.IEEETable, p)
}
func digest(p []byte) string {
	s := sha256.Sum256(p)
	return hex.EncodeToString(s[:])
}
func u32(b []byte, at int) uint32 { return le.Uint32(b[at:]) }
func u64(b []byte, at int) uint64 { return le.Uint64(b[at:]) }

func physicalID(b []byte) string {
	if len(b) != 32 {
		return ""
	}
	var s strings.Builder
	for i, v := range b {
		switch i {
		case 6, 10, 14, 18, 22, 26:
			s.WriteByte('-')
		}
		s.WriteByte(v)
	}
	return idText(s.String())
}

func areas(b []byte, at int, limit int64, allowOpen bool) ([]c.Span, int, error) {
	var out []c.Span
	for at >= 0 && at <= len(b)-16 {
		start, n := u64(b, at), u64(b, at+8)
		at += 16
		if start == 0 {
			if n != 0 {
				return nil, 0, badLabel
			}
			return out, at, nil
		}
		if start < 2048 || start%512 != 0 || n%512 != 0 || start >= uint64(limit) || n > uint64(limit)-start || n == 0 && !allowOpen {
			return nil, 0, badLabel
		}
		out = append(out, c.Span{Offset: int64(start), Length: int64(n)})
	}
	return nil, 0, badLabel
}

func parseLabel(b []byte, index int) (c.LVMInput, error) {
	var x c.LVMInput
	if len(b) != 512 || index < 0 || index > 3 || string(b[:8]) != "LABELONE" || u64(b, 8) != uint64(index) || string(b[24:32]) != "LVM2 001" || u32(b, 16) != checksum(b[20:]) {
		return x, badLabel
	}
	at := int(u32(b, 20))
	if at < 32 || at > len(b)-40 {
		return x, badLabel
	}
	x.PV = physicalID(b[at : at+32])
	device := u64(b, at+32)
	if x.PV == "" || device < 2048 || device > math.MaxInt64 {
		return x, badLabel
	}
	x.DeviceBytes = int64(device)
	x.LabelSector = index
	x.LabelDigest = digest(b)
	data, next, e := areas(b, at+40, x.DeviceBytes, true)
	if e != nil || len(data) == 0 {
		return x, badLabel
	}
	meta, next, e := areas(b, next, x.DeviceBytes, false)
	if e != nil || len(meta) > 2 {
		return x, badLabel
	}
	var reserved []c.Span
	if next <= len(b)-8 {
		version, flags := u32(b, next), u32(b, next+4)
		if version > 2 || flags&^uint32(1) != 0 {
			return x, badLabel
		}
		if version != 0 {
			reserved, _, e = areas(b, next+8, x.DeviceBytes, false)
			if e != nil {
				return x, e
			}
		}
	}
	for _, a := range meta {
		if a.Length < 1024 {
			return x, badLabel
		}
		x.Areas = append(x.Areas, c.LVMArea{Span: a})
	}
	all := append(append(append([]c.Span{}, data...), meta...), reserved...)
	for i, s := range all {
		if s.Length == 0 {
			end := x.DeviceBytes
			for _, other := range all {
				if other.Offset > s.Offset {
					end = min(end, other.Offset)
				}
			}
			s.Length = end - s.Offset
			all[i] = s
		}
		for _, prior := range all[:i] {
			if prior.Offset < s.End() && s.Offset < prior.End() {
				return x, badLabel
			}
		}
	}
	x.Data = all[:len(data):len(data)]
	return x, nil
}

func validHeader(b []byte, s c.Span) bool {
	return len(b) == 512 && s.Valid() && s.Length >= 1024 && u32(b, 0) == checksum(b[4:]) && string(b[4:20]) == " LVM2 x[5A%r0N*>" && u32(b, 20) == 1 && u64(b, 24) == uint64(s.Offset) && u64(b, 32) == uint64(s.Length)
}

// A circular metadata location may wrap to the sector after the header.
// At no point may the record overlap itself or include the header.
func ranges(s c.Span, offset, length uint64) ([]c.Span, error) {
	if !s.Valid() || s.Length < 1024 || offset < 512 || offset%512 != 0 || offset >= uint64(s.Length) || length < 1 || length > maxText || length > uint64(s.Length-512) {
		return nil, badArea
	}
	head := min(int64(length), s.Length-int64(offset))
	out := []c.Span{{Offset: s.Offset + int64(offset), Length: head}}
	if tail := int64(length) - head; tail > 0 {
		out = append(out, c.Span{Offset: s.Offset + 512, Length: tail})
	}
	return out, nil
}
