package binary

import (
	"context"
	"encoding/binary"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const (
	machMagic = 0xfeedface
	mach64    = 0xfeedfacf
	fatMagic  = 0xcafebabe
	fat64     = 0xcafebabf
)

func MachHeader(h []byte) bool {
	if len(h) < 8 {
		return false
	}
	switch be.Uint32(h) {
	case fatMagic, fat64:
		// Normal Java class headers share the first magic but have a
		// different layout and a larger major-version field.
		n := be.Uint32(h[4:])
		return n > 0 && n <= 32
	case machMagic, mach64, 0xcefaedfe, 0xcffaedfe:
		return be.Uint32(h[4:]) != 0
	}
	return false
}

func Mach(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "macho")
	if e != nil {
		return nil, e
	}
	h, ok, e := s.read(0, 8)
	if e != nil || !ok || !MachHeader(h) {
		return nil, e
	}
	magic := be.Uint32(h)
	var end int64
	if magic == fatMagic || magic == fat64 {
		s.codec = "macho-fat"
		if magic == fat64 {
			s.codec += "64"
		}
		end, ok, e = s.machMulti(int(be.Uint32(h[4:])), magic == fat64)
	} else {
		end, ok, e = s.machThin(0, 0, false)
	}
	if e != nil {
		return nil, e
	}
	if !ok {
		return s.result(8, "unbounded", "Mach-O slice, load command or file-backed range missing, inconsistent or not supported")
	}
	return s.result(end, "structured", "Mach-O architecture, load commands and referenced file ranges agree, no payload or code signature verification")
}
func (s scope) machMulti(n int, wide bool) (int64, bool, error) {
	size := 20
	if wide {
		size = 32
	}
	table, ok, e := s.read(8, int64(size*n))
	if e != nil || !ok {
		return 0, false, e
	}
	end := int64(8 + len(table))
	occupied := []c.Span{{Length: end}}
	seen := map[uint64]bool{}
	for ; len(table) > 0; table = table[size:] {
		cpu, sub := be.Uint32(table), be.Uint32(table[4:])
		key := be.Uint64(table)
		if cpu == 0 || seen[key] {
			return 0, false, nil
		}
		seen[key] = true
		offset, length, align := int64(be.Uint32(table[8:])), int64(be.Uint32(table[12:])), be.Uint32(table[16:])
		if wide {
			offset, length, align = int64(be.Uint64(table[8:])), int64(be.Uint64(table[16:])), be.Uint32(table[24:])
			if be.Uint32(table[28:]) != 0 {
				return 0, false, nil
			}
		}
		w := c.Span{Offset: offset, Length: length}
		if !w.Valid() || w.End() > s.limit || align > 30 || offset%(1<<align) != 0 {
			return 0, false, nil
		}
		for _, b := range occupied {
			if b.Offset < w.End() && w.Offset < b.End() {
				return 0, false, nil
			}
		}
		occupied = append(occupied, w)
		part := s
		part.off += offset
		part.limit = length
		// Fat sizes are authoritative for padding. The inner commands must
		// nevertheless fit entirely in that slice and match its CPU identity.
		if _, ok, e := part.machThin(cpu, sub, true); e != nil || !ok {
			return 0, false, e
		}
		end = max(end, w.End())
	}
	return end, true, nil
}

type machFile struct {
	order                     binary.ByteOrder
	wide                      bool
	end, limit, header, entry int64
	segment, body             bool
}

func (m *machFile) word(b []byte) int64 { return int64(m.order.Uint32(b)) }
func (m *machFile) field(b []byte) int64 {
	if m.wide {
		return int64(m.order.Uint64(b))
	}
	return m.word(b)
}
func (m *machFile) include(at, n int64) bool {
	if n == 0 {
		return true
	}
	if at < 0 || n < 0 || at > m.limit || n > m.limit-at {
		return false
	}
	if at+n > m.header {
		m.body = true
	}
	m.end = max(m.end, at+n)
	return true
}
func (m *machFile) pairs(b []byte, units ...int64) bool {
	if len(b) != 8*len(units) {
		return false
	}
	for _, k := range units {
		off, n := m.word(b), m.word(b[4:])*k
		if n > 0 && off < m.header || !m.include(off, n) {
			return false
		}
		b = b[8:]
	}
	return true
}
func (s *scope) machThin(cpu, sub uint32, match bool) (int64, bool, error) {
	h, ok, e := s.read(0, 28)
	if e != nil || !ok {
		return 0, false, e
	}
	m := machFile{limit: s.limit, order: be}
	magic := be.Uint32(h)
	if magic != machMagic && magic != mach64 {
		m.order = le
		magic = le.Uint32(h)
	}
	if magic != machMagic && magic != mach64 {
		return 0, false, nil
	}
	m.wide = magic == mach64
	base, align := int64(28), int64(4)
	s.codec = "macho32"
	if m.wide {
		base, align = 32, 8
		s.codec = "macho64"
	}
	if m.order == be {
		s.codec += "-be"
	} else {
		s.codec += "-le"
	}
	typ, n, size := m.word(h[12:]), m.word(h[16:]), m.word(h[20:])
	arch := m.order.Uint32(h[4:])
	if typ < 1 || typ > 11 || arch == 0 || n < 1 || n > 65536 || size < n*8 || size > 8<<20 || size%align != 0 ||
		match && (arch != cpu || m.order.Uint32(h[8:]) != sub) {
		return 0, false, nil
	}
	b, ok, e := s.read(28, base-28+size)
	if e != nil || !ok {
		return 0, false, e
	}
	b = b[base-28:]
	m.header = base + size
	m.end = m.header
	for i := int64(0); i < n; i++ {
		if len(b) < 8 {
			return 0, false, nil
		}
		cmd, length := m.word(b), m.word(b[4:])
		if length < 8 || length%align != 0 || length > int64(len(b)) || !m.command(cmd, b[:length]) {
			return 0, false, nil
		}
		b = b[length:]
	}
	return m.end, len(b) == 0 && m.segment && m.body && m.entry < m.end, nil
}

func (m *machFile) command(cmd int64, b []byte) bool {
	switch cmd {
	case 1, 0x19:
		if (cmd == 0x19) != m.wide {
			return false
		}
		return m.loadSegment(b)
	case 2: // symbol and string tables
		width := int64(12)
		if m.wide {
			width = 16
		}
		return m.pairs(b[8:], width, 1)
	case 0xb: // dynamic symbol auxiliary tables
		width := int64(52)
		if m.wide {
			width = 56
		}
		return len(b) == 80 && m.pairs(b[32:], 8, width, 4, 4, 8, 8)
	case 3:
		return len(b) == 16 && m.pairs(b[8:], 1)
	case 0x16:
		return len(b) == 16 && m.pairs(b[8:], 4)
	case 0x22, 0x80000022:
		return m.pairs(b[8:], 1, 1, 1, 1, 1)
	case 0x1d, 0x1e, 0x26, 0x29, 0x2b, 0x2e, 0x80000033, 0x80000034, 0x36, 0x37, 0x38:
		return m.pairs(b[8:], 1)
	case 0x31:
		return len(b) == 40 && m.include(int64(m.order.Uint64(b[24:])), int64(m.order.Uint64(b[32:])))
	case 0x21, 0x2c:
		// Record the original covered bytes without interpreting the payload.
		return (cmd == 0x21 && len(b) == 20 || cmd == 0x2c && len(b) == 24) && m.include(m.word(b[8:]), m.word(b[12:]))
	case 0x32: // build versions and tool entries
		return len(b) >= 24 && int64(len(b)) == 24+8*m.word(b[20:])
	case 0x80000028:
		if len(b) != 24 || m.entry != 0 {
			return false
		}
		m.entry = int64(m.order.Uint64(b[8:]))
		return m.entry >= m.header && m.entry < m.limit
	case 0x1b:
		return len(b) == 24
	case 0x24, 0x25, 0x2a, 0x2f, 0x30:
		return len(b) == 16
	case 0xc, 0xd, 0x80000018, 0x8000001f, 0x20, 0x80000023:
		return len(b) >= 24 && m.word(b[8:]) >= 24 && m.word(b[8:]) < int64(len(b))
	case 0xe, 0xf, 0x12, 0x13, 0x14, 0x15, 0x8000001c, 0x27:
		return len(b) >= 12 && m.word(b[8:]) >= 12 && m.word(b[8:]) < int64(len(b))
	case 4, 5, 6, 7, 8, 9, 0xa, 0x10, 0x11, 0x17, 0x1a, 0x2d:
		return len(b) >= 12
	default:
		return false
	}
}

func (m *machFile) loadSegment(b []byte) bool {
	base, section, w := 56, 68, 4
	if m.wide {
		base, section, w = 72, 80, 8
	}
	if len(b) < base || int64(len(b)-base) != int64(section)*m.word(b[base-8:]) {
		return false
	}
	off, n := m.field(b[24+2*w:]), m.field(b[24+3*w:])
	if !m.include(off, n) {
		return false
	}
	m.segment = true
	for b = b[base:]; len(b) > 0; b = b[section:] {
		header := b[32+2*w:]
		length, pos := m.field(b[32+w:]), m.word(header)
		if length < 0 || m.word(header[4:]) > 31 || !m.pairs(header[8:16], 8) {
			return false
		}
		switch m.word(header[16:]) & 255 {
		case 1, 0xc, 0x12: // zero fill, large zero fill, thread-local zero fill
			continue
		}
		if length > 0 && (pos < m.header || pos < off || length > n || pos-off > n-length) {
			return false
		}
	}
	return true
}
