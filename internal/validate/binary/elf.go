package binary

import (
	"context"
	"encoding/binary"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

func ELFHeader(h []byte) bool {
	return len(h) >= 16 && string(h[:4]) == "\x7fELF" && (h[4] == 1 || h[4] == 2) && (h[5] == 1 || h[5] == 2) && h[6] == 1
}

type elfLayout struct {
	scope
	order      binary.ByteOrder
	wide       bool
	eh, ph, sh int64
	end        int64
}

func (x *elfLayout) half(b []byte) int64 { return int64(x.order.Uint16(b)) }
func (x *elfLayout) word(b []byte) int64 { return int64(x.order.Uint32(b)) }
func (x *elfLayout) offset(b []byte) int64 {
	if x.wide {
		return int64(x.order.Uint64(b))
	}
	return x.word(b)
}
func (x *elfLayout) include(off, n int64) bool {
	if off < 0 || n < 0 || off > x.limit || n > x.limit-off {
		return false
	}
	x.end = max(x.end, off+n)
	return true
}

func ELF(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "elf")
	if e != nil {
		return nil, e
	}
	id, ok, e := s.read(0, 16)
	if e != nil || !ok || !ELFHeader(id) {
		return nil, e
	}
	x := elfLayout{scope: s, order: le, eh: 52, ph: 32, sh: 40}
	x.codec = "elf32"
	if id[4] == 2 {
		x.wide, x.eh, x.ph, x.sh = true, 64, 56, 64
		x.codec = "elf64"
	}
	if id[5] == 2 {
		x.order = be
		x.codec += "-be"
	} else {
		x.codec += "-le"
	}
	x.end = x.eh
	ok, e = x.layout()
	if e != nil {
		return nil, e
	}
	if !ok {
		return x.result(16, "unbounded", "ELF header, file-backed segments or sections unavailable, inconsistent or outside supported limits")
	}
	return x.result(x.end, "structured", "ELF header, program and section ranges agree through last referenced file byte, excludes memory-only sizes and unreferenced trailers")
}

func (x *elfLayout) layout() (bool, error) {
	h, ok, e := x.read(0, x.eh)
	if e != nil || !ok {
		return false, e
	}
	typ := x.half(h[16:])
	if typ < 1 || typ > 4 || x.half(h[18:]) == 0 || x.word(h[20:]) != 1 {
		return false, nil
	}
	stride := 4
	if x.wide {
		stride = 8
	}
	ph, sh := x.offset(h[24+stride:]), x.offset(h[24+2*stride:])
	fields := h[x.eh-12:]
	phsz, pn := x.half(fields[2:]), x.half(fields[4:])
	shsz, sn, strings := x.half(fields[6:]), x.half(fields[8:]), x.half(fields[10:])
	if x.half(fields) != x.eh || ph < 0 || sh < 0 {
		return false, nil
	}
	if sh == 0 {
		if sn != 0 || strings != 0 || pn == 65535 {
			return false, nil
		}
	} else {
		if sh < x.eh || shsz != x.sh {
			return false, nil
		}
		first, ok, e := x.read(sh, x.sh)
		if e != nil || !ok || x.word(first) != 0 || x.word(first[4:]) != 0 {
			return false, e
		}
		// Extended numbering is carried in the null section, never in payload.
		extra := first[8+3*stride:]
		if sn == 0 {
			sn = x.offset(extra)
		}
		if strings == 65535 {
			strings = x.word(extra[stride:])
		}
		if pn == 65535 {
			pn = x.word(extra[stride+4:])
		}
		if sn < 1 || sn > 1<<17 || strings >= sn || !x.include(sh, sn*x.sh) {
			return false, nil
		}
	}
	if pn == 0 {
		if ph != 0 {
			return false, nil
		}
	} else {
		if ph < x.eh || phsz != x.ph || pn > 1<<17 || !x.include(ph, pn*x.ph) {
			return false, nil
		}
		if sh != 0 && ph < sh+sn*x.sh && sh < ph+pn*x.ph {
			return false, nil
		}
	}
	if (typ == 2 || typ == 3 || typ == 4) && pn == 0 || typ == 1 && sn < 2 {
		return false, nil
	}
	loaded, notes := false, false
	if pn != 0 {
		b, ok, e := x.read(ph, x.ph*pn)
		if e != nil || !ok {
			return false, e
		}
		for ; len(b) > 0; b = b[x.ph:] {
			k := x.word(b)
			if k == 0 {
				continue
			}
			row := b[4:]
			if x.wide {
				row = b[8:]
			}
			off, size := x.offset(row), x.offset(row[3*stride:])
			if size < 0 || size != 0 && !x.include(off, size) {
				return false, nil
			}
			if k == 4 && size > 0 {
				notes = true
			}
			if k == 1 {
				mem, align, addr := x.offset(row[4*stride:]), x.offset(b[x.ph-int64(stride):]), x.offset(row[stride:])
				// Addresses may use the entire unsigned address space. Only the
				// low alignment bits matter and must agree with the file offset.
				if mem < size || align < 0 || align != 0 && align&(align-1) != 0 || align > 1 && (addr^off)&(align-1) != 0 {
					return false, nil
				}
				if size > 0 {
					loaded = true
				}
			}
		}
	}
	if (typ == 2 || typ == 3) && !loaded || typ == 4 && !notes && !loaded {
		return false, nil
	}
	if sn <= 1 {
		return pn > 0, nil
	}
	return x.sections(sh, sn, strings, ph, pn, stride)
}

// NOBITS (including a large .bss) can describe an arbitrarily long
// memory allocation without adding a single byte to the file.
func (x *elfLayout) sections(sh, count, strtab, ph, programs int64, w int) (bool, error) {
	table, ok, e := x.read(sh, x.sh*count)
	if e != nil || !ok {
		return false, e
	}
	occupied := []c.Span{{Length: x.eh}, {Offset: sh, Length: count * x.sh}}
	if programs > 0 {
		occupied = append(occupied, c.Span{Offset: ph, Length: programs * x.ph})
	}
	var stringSize, largest int64
	for i := int64(1); i < count; i++ {
		h := table[i*x.sh:]
		name, kind := x.word(h), x.word(h[4:])
		if kind == 0 {
			continue
		}
		largest = max(largest, name)
		off, size := x.offset(h[8+2*w:]), x.offset(h[8+3*w:])
		align, unit := x.offset(h[16+4*w:]), x.offset(h[16+5*w:])
		if size < 0 || align < 0 || align != 0 && align&(align-1) != 0 || unit < 0 || unit > 0 && size%unit != 0 {
			return false, nil
		}
		if kind == 8 || size == 0 {
			continue
		}
		if !x.include(off, size) {
			return false, nil
		}
		occupied = append(occupied, c.Span{Offset: off, Length: size})
		if i == strtab {
			if kind != 3 {
				return false, nil
			}
			stringSize = size
			for _, at := range []int64{off, off + size - 1} {
				ch, ok, e := x.read(at, 1)
				if e != nil || !ok || ch[0] != 0 {
					return false, e
				}
			}
		}
	}
	if strtab == 0 && largest != 0 || strtab != 0 && largest >= stringSize {
		return false, nil
	}
	slices.SortFunc(occupied, func(a, b c.Span) int {
		if a.Offset < b.Offset {
			return -1
		}
		if a.Offset > b.Offset {
			return 1
		}
		return 0
	})
	for i := 1; i < len(occupied); i++ {
		if occupied[i].Offset < occupied[i-1].End() {
			return false, nil
		}
	}
	return true, nil
}
