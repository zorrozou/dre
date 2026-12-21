package binary

import (
	"context"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

func PEHeader(h []byte) bool {
	if len(h) < 64 || string(h[:2]) != "MZ" {
		return false
	}
	offset := le.Uint32(h[60:])
	return offset >= 64 && offset <= 16<<20
}

type pePart struct {
	rva, virtual, raw, size int64
}
type peLayout struct {
	scope
	head, end int64
	parts     []pePart
}

func pe32(b []byte) int64 { return int64(le.Uint32(b)) }
func pe16(b []byte) int64 { return int64(le.Uint16(b)) }
func (x *peLayout) include(at, n int64) bool {
	if at < x.head || n <= 0 || at > x.limit || n > x.limit-at {
		return false
	}
	x.end = max(x.end, at+n)
	return true
}
func (x *peLayout) mapRVA(rva, n int64) int64 {
	if rva > 0 && rva+n <= x.head {
		return rva
	}
	for _, s := range x.parts {
		if s.rva <= rva && rva-s.rva+n <= s.size {
			return s.raw + (rva - s.rva)
		}
	}
	return -1
}
func PE(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "pe")
	if e != nil {
		return nil, e
	}
	b, ok, e := s.read(0, 64)
	if e != nil || !ok || !PEHeader(b) {
		return nil, e
	}
	start := pe32(b[60:])
	h, ok, e := s.read(start, 24)
	if e != nil || !ok || string(h[:4]) != "PE\x00\x00" {
		return nil, e
	}
	x := peLayout{scope: s}
	ok, e = x.layout(h, start+24)
	if e != nil {
		return nil, e
	}
	if !ok {
		return x.result(start+24, "unbounded", "PE file-backed sections, optional header or auxiliary tables incomplete or unsupported")
	}
	return x.result(x.end, "structured", "PE sections and explicit file offsets agree, no signature, payload or unreferenced overlay verification")
}

func (x *peLayout) layout(h []byte, at int64) (bool, error) {
	machine, n, hlen := pe16(h[4:]), pe16(h[6:]), pe16(h[20:])
	if machine == 0 || n < 1 || n > 96 || hlen < 96 || pe16(h[22:])&2 == 0 {
		return false, nil
	}
	b, ok, e := x.read(at, hlen+40*n)
	if e != nil || !ok {
		return false, e
	}
	var base int64
	switch pe16(b) {
	case 0x10b:
		base = 96
		x.codec = "pe32"
	case 0x20b:
		base = 112
		x.codec = "pe32+"
	default:
		return false, nil
	}
	if hlen < base {
		return false, nil
	}
	switch machine {
	case 0x14c, 0x1c0, 0x1c4:
		if base != 96 {
			return false, nil
		}
	case 0x8664, 0xaa64, 0x200:
		if base != 112 {
			return false, nil
		}
	}
	dirs := pe32(b[base-4:])
	if dirs > (hlen-base)/8 {
		return false, nil
	}
	vAlign, fAlign, image := pe32(b[32:]), pe32(b[36:]), pe32(b[56:])
	x.head = pe32(b[60:])
	x.end = x.head
	if fAlign == 0 || fAlign > 65536 || fAlign&(fAlign-1) != 0 || vAlign < fAlign || vAlign&(vAlign-1) != 0 ||
		vAlign < 4096 && vAlign != fAlign || fAlign < 512 && fAlign != vAlign ||
		image%vAlign != 0 || image < x.head || x.head%fAlign != 0 || x.head < at+int64(len(b)) || x.head > x.limit {
		return false, nil
	}
	lastRVA := x.head
	for j := int64(0); j < n; j++ {
		a := b[hlen+40*j:]
		s := pePart{virtual: pe32(a[8:]), rva: pe32(a[12:]), size: pe32(a[16:]), raw: pe32(a[20:])}
		if s.rva < lastRVA || s.rva%vAlign != 0 || s.rva+max(s.virtual, s.size) > image {
			return false, nil
		}
		lastRVA = s.rva + max(s.virtual, s.size)
		if s.size == 0 {
			continue
		}
		if s.raw%fAlign != 0 || s.size%fAlign != 0 || !x.include(s.raw, s.size) {
			return false, nil
		}
		x.parts = append(x.parts, s)
	}
	if len(x.parts) == 0 {
		return false, nil
	}
	slices.SortFunc(x.parts, func(a, b pePart) int {
		if a.raw < b.raw {
			return -1
		}
		if a.raw > b.raw {
			return 1
		}
		return 0
	})
	for i := 1; i < len(x.parts); i++ {
		if x.parts[i].raw < x.parts[i-1].raw+x.parts[i-1].size {
			return false, nil
		}
	}
	// A COFF string table follows the symbol records, including the case
	// where there are zero symbols but the string table is still present.
	sym, count := pe32(h[12:]), pe32(h[16:])
	if sym == 0 && count > 0 {
		return false, nil
	}
	if sym != 0 {
		if sym < x.head {
			return false, nil
		}
		pos := sym + count*18
		str, ok, e := x.read(pos, 4)
		if e != nil || !ok || pe32(str) < 4 || !x.include(sym, count*18+pe32(str)) {
			return false, e
		}
	}
	for i := int64(0); i < dirs; i++ {
		item := b[base+8*i:]
		address, size := pe32(item), pe32(item[4:])
		if size == 0 {
			continue
		}
		if address == 0 {
			return false, nil
		}
		if i == 4 {
			// This one directory is file-relative, not an RVA. Inspect record
			// framing only. Its contents are opaque to a data recovery reader.
			if !x.include(address, size) || address%8 != 0 || size%8 != 0 {
				return false, nil
			}
			for _, s := range x.parts {
				if address < s.raw+s.size && s.raw < address+size {
					return false, nil
				}
			}
			for j := 0; size > 0; j++ {
				if j >= 4096 {
					return false, nil
				}
				rec, ok, e := x.read(address, 8)
				if e != nil || !ok {
					return false, e
				}
				length := pe32(rec)
				step := (length + 7) &^ 7
				if length < 8 || step > size {
					return false, nil
				}
				address += step
				size -= step
			}
			continue
		}
		if address+size > image {
			return false, nil
		}
		if i == 6 {
			ok, e := x.debug(address, size)
			if e != nil || !ok {
				return false, e
			}
		}
	}
	return true, nil
}
func (x *peLayout) debug(rva, n int64) (bool, error) {
	if n > 28*4096 || n%28 != 0 {
		return false, nil
	}
	at := x.mapRVA(rva, n)
	if at < 0 {
		return false, nil
	}
	b, ok, e := x.read(at, n)
	if e != nil || !ok {
		return false, e
	}
	for len(b) > 0 {
		size, loc, file := pe32(b[16:]), pe32(b[20:]), pe32(b[24:])
		if size > 0 && (!x.include(file, size) || loc != 0 && x.mapRVA(loc, size) != file) {
			return false, nil
		}
		b = b[28:]
	}
	return true, nil
}
