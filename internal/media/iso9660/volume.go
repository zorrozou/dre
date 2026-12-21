// Package iso9660 shares read-only ECMA-119 descriptor checks between
// whole-image carving and file-level enumeration. All offsets are relative
// to one authorized session. Only 2048-byte logical blocks are supported.
package iso9660

import "encoding/binary"

const (
	Block     = 2048
	Primary   = 16 * Block
	Signature = "\x01CD001\x01"
)

var le = binary.LittleEndian
var be = binary.BigEndian

type Read func(off, size int64) ([]byte, bool, error)

type Descriptor struct {
	Size                        int64
	Root, RootBytes             int64
	Paths, Little, Big          int64
	OptionalLittle, OptionalBig int64
	Joliet                      bool
}
type Set struct {
	Main      Descriptor
	Alternate *Descriptor
	End       int64 // first byte past the descriptor terminator
}

// Both16 and Both32 cross-check the two byte orders at the point of use.
func Both16(b []byte) (int64, bool) {
	if len(b) < 4 {
		return 0, false
	}
	n := le.Uint16(b)
	return int64(n), n == be.Uint16(b[2:])
}
func Both32(b []byte) (int64, bool) {
	if len(b) < 8 {
		return 0, false
	}
	n := le.Uint32(b)
	return int64(n), n == be.Uint32(b[4:])
}

func within(off, n, limit int64) bool {
	return off >= Primary+2*Block && n > 0 && n <= limit && off <= limit-n
}

func parse(b []byte, alt bool) (Descriptor, bool) {
	var d Descriptor
	if len(b) != Block || string(b[1:7]) != "CD001\x01" || b[7] != 0 || b[881] != 1 || !alt && b[0] != 1 || alt && b[0] != 2 {
		return d, false
	}
	pages, a := Both32(b[80:])
	count, c := Both16(b[120:])
	serial, e := Both16(b[124:])
	size, f := Both16(b[128:])
	paths, g := Both32(b[132:])
	if !a || !c || !e || !f || !g || size != Block || count != 1 || serial != 1 || pages < 19 || paths < 10 {
		return d, false
	}
	d.Size = pages * Block
	d.Paths = paths
	d.Little = int64(le.Uint32(b[140:])) * Block
	d.Big = int64(be.Uint32(b[148:])) * Block
	d.OptionalLittle = int64(le.Uint32(b[144:])) * Block
	d.OptionalBig = int64(be.Uint32(b[152:])) * Block
	if !within(d.Little, paths, d.Size) || !within(d.Big, paths, d.Size) || overlaps(d.Little, paths, d.Big, paths) {
		return d, false
	}
	root := b[156:190]
	if root[0] != 34 || root[1] != 0 || root[25] != 2 || root[26] != 0 || root[27] != 0 || root[32] != 1 || root[33] != 0 {
		return d, false
	}
	location, j := Both32(root[2:])
	length, k := Both32(root[10:])
	volume, l := Both16(root[28:])
	d.Root = location * Block
	d.RootBytes = length
	if !j || !k || !l || volume != 1 || length%Block != 0 || !within(d.Root, length, d.Size) ||
		overlaps(d.Little, d.Paths, d.Root, length) || overlaps(d.Big, d.Paths, d.Root, length) {
		return d, false
	}
	d.Joliet = alt
	return d, true
}

func overlaps(a, n, b, m int64) bool { return a < b+m && b < a+n }
func (d Descriptor) validAfter(end int64) bool {
	return d.Root >= end && d.Little >= end && d.Big >= end
}

// Open requires a primary descriptor at sector 16 and a bounded,
// terminated descriptor sequence. A supplementary tree may not redefine
// the size of an image or replace the primary root.
func Open(read Read, limit int64) (Set, bool, error) {
	var out Set
	if read == nil || limit < 19*Block {
		return out, false, nil
	}
	b, ok, e := read(Primary, Block)
	if e != nil || !ok {
		return out, false, e
	}
	d, ok := parse(b, false)
	if !ok || d.Size > limit {
		return out, false, nil
	}
	out.Main = d
	for p := int64(Primary + Block); p <= d.Size-Block && p < Primary+64*Block; p += Block {
		next, ok, e := read(p, Block)
		if e != nil || !ok {
			return Set{}, false, e
		}
		if len(next) != Block || string(next[1:7]) != "CD001\x01" {
			return Set{}, false, nil
		}
		switch next[0] {
		case 255:
			out.End = p + Block
			if !d.validAfter(out.End) || out.Alternate != nil && !out.Alternate.validAfter(out.End) {
				return Set{}, false, nil
			}
			return out, true, nil
		case 0: // boot record, no file entry or origin inferred
		case 2:
			aux, ok := parse(next, true)
			if !ok || aux.Size != d.Size {
				return Set{}, false, nil
			}
			switch string(next[88:91]) {
			case "%/@", "%/C", "%/E":
				if out.Alternate != nil {
					return Set{}, false, nil
				}
				out.Alternate = &aux
			}
		default:
			return Set{}, false, nil
		}
	}
	return Set{}, false, nil
}
