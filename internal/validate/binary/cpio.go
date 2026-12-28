package binary

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// https://manpages.debian.org/bookworm/libarchive-dev/cpio.5.en.html
// https://docs.kernel.org/driver-api/early-userspace/buffer-format.html
type cpioMember struct {
	format       string
	fixed, align int64
	mode, links  uint32
	names, size  int64
	sum          uint32
}

func cpioFormat(p []byte) (string, int64) {
	if len(p) < 6 {
		return "", 0
	}
	switch string(p[:2]) {
	case "\xc7\x71":
		return "bin-le", 26
	case "\x71\xc7":
		return "bin-be", 26
	}
	switch string(p[:6]) {
	case "070707":
		return "odc", 76
	case "070701":
		return "newc", 110
	case "070702":
		return "crc", 110
	}
	return "", 0
}

// Integer fields are fixed width, without whitespace, signs or prefixes.
// Inputs are at most 11 octal or 8 hexadecimal digits.
func cpioNumber(b []byte, base int64) int64 {
	n := int64(0)
	for _, v := range b {
		var d byte
		switch {
		case v >= '0' && v <= '9':
			d = v - '0'
		case v >= 'a' && v <= 'f':
			d = v - 'a' + 10
		case v >= 'A' && v <= 'F':
			d = v - 'A' + 10
		default:
			return -1
		}
		if int64(d) >= base {
			return -1
		}
		n = n*base + int64(d)
	}
	return n
}

func parseCPIO(p []byte) (cpioMember, bool) {
	f, n := cpioFormat(p)
	if n == 0 || int64(len(p)) < n {
		return cpioMember{}, false
	}
	m := cpioMember{format: f, fixed: n}
	switch f {
	case "bin-le", "bin-be":
		var order binary.ByteOrder = le
		if f == "bin-be" {
			order = be
		}
		m.align = 2
		m.mode = uint32(order.Uint16(p[6:]))
		m.links = uint32(order.Uint16(p[12:]))
		m.names = int64(order.Uint16(p[20:]))
		// Even on a little-endian writer the high word comes first.
		m.size = int64(order.Uint16(p[22:]))<<16 | int64(order.Uint16(p[24:]))
	case "odc":
		m.align = 1
		var values [10]int64
		at := 6
		for i, w := range [...]int{6, 6, 6, 6, 6, 6, 6, 11, 6, 11} {
			values[i] = cpioNumber(p[at:at+w], 8)
			if values[i] < 0 {
				return cpioMember{}, false
			}
			at += w
		}
		m.mode, m.links = uint32(values[2]), uint32(values[5])
		m.names, m.size = values[8], values[9]
	default:
		m.align = 4
		var values [13]int64
		for i := range values {
			values[i] = cpioNumber(p[6+i*8:14+i*8], 16)
			if values[i] < 0 {
				return cpioMember{}, false
			}
		}
		m.mode, m.links = uint32(values[1]), uint32(values[4])
		m.names, m.size, m.sum = values[11], values[6], uint32(values[12])
		if f == "newc" && m.sum != 0 {
			return cpioMember{}, false
		}
	}
	if m.names < 2 || m.names > 4096 || m.mode > 0xffff {
		return cpioMember{}, false
	}
	switch m.mode & 0170000 {
	case 0100000, 0120000:
	case 0010000, 0020000, 0040000, 0060000, 0140000:
		if m.size != 0 {
			return cpioMember{}, false
		}
	default:
		// Allow a zero-mode trailer, but never accept it as a regular file.
		if m.mode != 0 || m.names < 11 || m.size != 0 {
			return cpioMember{}, false
		}
	}
	return m, true
}

func allZero(p []byte) bool {
	for _, b := range p {
		if b != 0 {
			return false
		}
	}
	return true
}

func cpioName(name []byte, extra bool) (string, bool) {
	i := bytes.IndexByte(name, 0)
	if i <= 0 || !extra && i != len(name)-1 {
		return "", false
	}
	if !allZero(name[i:]) {
		return "", false
	}
	return string(name[:i]), true
}

func CPIOHeader(p []byte) bool {
	m, ok := parseCPIO(p)
	if !ok || m.mode == 0 || m.links == 0 || int64(len(p)) <= m.fixed {
		return false
	}
	name := p[m.fixed:min(int64(len(p)), m.fixed+m.names)]
	if int64(len(name)) < m.names {
		// Linux permits redundant NULs at the end of a newc pathname.
		if m.align == 4 && bytes.IndexByte(name, 0) >= 0 {
			_, ok := cpioName(name, true)
			return ok
		}
		return bytes.IndexByte(name, 0) < 0
	}
	value, ok := cpioName(name, m.align == 4)
	return ok && value != "TRAILER!!!"
}

func PrepareCPIO(ctx context.Context, v content.View, starts, _ []int64, q c.Request) (validate.Prepared, error) {
	return prepareRecords(ctx, v, starts, q, cpioArchive)
}
func CPIO(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return cpioArchive(ctx, v, off, q, nil)
}

func cpioSum(s scope, at, n int64) (uint32, bool, error) {
	var sum uint32
	if n == 0 {
		return 0, true, nil
	}
	missing := false
	err := s.v.Read(s.ctx, c.Span{Offset: s.off + at, Length: n}, func(p content.Piece) error {
		if len(p.Bytes) == 0 {
			missing = true
			return nil
		}
		for _, b := range p.Bytes {
			sum += uint32(b)
		}
		return s.ctx.Err()
	})
	return sum, !missing, err
}

func cpioArchive(ctx context.Context, v content.View, off int64, q c.Request, owned recordSet) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "cpio")
	if e != nil {
		return nil, e
	}
	p, ok, e := s.read(0, 6)
	if e != nil || !ok {
		return nil, e
	}
	format, fixed := cpioFormat(p)
	if fixed == 0 {
		return nil, nil
	}
	at := int64(0)
	checks, uncertain := 0, 0
	for count := 0; ; count++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		h, ok, e := s.read(at, fixed)
		if e != nil {
			return nil, e
		}
		if !ok {
			return s.interrupted(at, 6, "unbounded", "missing cpio header or trailer")
		}
		m, valid := parseCPIO(h)
		if !valid || m.format != format {
			return s.interrupted(at, 6, "failed", "invalid or inconsistent cpio header")
		}
		// Align relative to the archive, not an enclosing sector or view.
		header := (fixed + m.names + m.align - 1) &^ (m.align - 1)
		body := (m.size + m.align - 1) &^ (m.align - 1)
		if header > s.limit-at || body > s.limit-at-header {
			return s.interrupted(at, 6, "unbounded", "cpio member exceeds available record")
		}
		raw, ok, e := s.read(at+fixed, header-fixed)
		if e != nil {
			return nil, e
		}
		if !ok {
			return s.interrupted(at, 6, "unbounded", "missing cpio name or padding")
		}
		name, ok := cpioName(raw[:m.names], m.align == 4)
		if !ok || !allZero(raw[m.names:]) {
			return s.interrupted(at, 6, "failed", "invalid cpio name or padding")
		}
		if name == "TRAILER!!!" {
			if count == 0 {
				return nil, nil
			}
			if m.size != 0 || m.sum != 0 {
				return s.interrupted(at, 6, "failed", "cpio trailer carries data")
			}
			owned.claim(s.off + at)
			return s.result(at+header, "structured", fmt.Sprintf("%d %s cpio members and trailer; %d additive data checks passed, %d unavailable or omitted; no whole-archive checksum", count, format, checks, uncertain))
		}
		if count >= 100000 {
			return s.interrupted(at, 6, "unbounded", "cpio member count limit")
		}
		if m.mode == 0 || m.links == 0 {
			return s.interrupted(at, 6, "failed", "invalid cpio file type or link count")
		}
		data := at + header
		if m.size < body {
			pad, ok, e := s.read(data+m.size, body-m.size)
			if e != nil {
				return nil, e
			}
			if !ok {
				return s.interrupted(at, 6, "unbounded", "unavailable cpio data padding")
			}
			if !allZero(pad) {
				return s.interrupted(at, 6, "failed", "invalid cpio data padding")
			}
		}
		if format == "crc" {
			sum, available, e := cpioSum(s, data, m.size)
			if e != nil {
				return nil, e
			}
			switch {
			case !available:
				uncertain++
			case m.mode&0170000 == 0120000 && m.sum == 0:
				// GNU cpio -H crc omits the checksum of symlink data.
				uncertain++
			case sum != m.sum:
				return s.interrupted(at, 6, "failed", "cpio additive data checksum mismatch")
			case m.size > 0:
				checks++
			}
		}
		if count > 0 {
			owned.claim(s.off + at)
		}
		at = data + body
	}
}
