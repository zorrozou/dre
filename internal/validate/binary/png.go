package binary

import (
	"context"
	"hash/crc32"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const PNGMagic = "\x89PNG\r\n\x1a\n"

func validIHDR(h []byte) bool {
	if len(h) != 13 {
		return false
	}
	w, y := be.Uint32(h), be.Uint32(h[4:])
	if w == 0 || y == 0 || w > 0x7fffffff || y > 0x7fffffff || h[10] != 0 || h[11] != 0 || h[12] > 1 {
		return false
	}
	switch h[9] {
	case 0:
		return h[8] == 1 || h[8] == 2 || h[8] == 4 || h[8] == 8 || h[8] == 16
	case 2, 4, 6:
		return h[8] == 8 || h[8] == 16
	case 3:
		return h[8] == 1 || h[8] == 2 || h[8] == 4 || h[8] == 8
	}
	return false
}

func pngTag(b []byte) bool {
	for _, x := range b {
		if !(x >= 'a' && x <= 'z' || x >= 'A' && x <= 'Z') {
			return false
		}
	}
	return len(b) == 4 && b[2]&32 == 0
}

// Check the stored chunk envelope, including every ancillary CRC. No
// compressed stream or embedded object is expanded to determine an end.
func PNG(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "png")
	if e != nil {
		return nil, e
	}
	sig, ok, e := s.read(0, 8)
	if e != nil || !ok || string(sig) != PNGMagic {
		return nil, e
	}
	uncertain := func() ([]validate.Match, error) {
		return s.result(8, "unbounded", "PNG chunk order, size, header or terminal record unavailable or invalid")
	}
	var depth, color byte
	var palette, data, closed, failed, gap bool
	var compressed int64
	p := int64(8)
	for count := 0; count < 65536; count++ {
		h, ok, e := s.read(p, 8)
		if e != nil {
			return nil, e
		}
		if !ok || !pngTag(h[4:]) {
			return uncertain()
		}
		n := int64(be.Uint32(h))
		if n > 0x7fffffff || n > s.limit-p-12 {
			return uncertain()
		}
		tag := string(h[4:])
		if count == 0 && tag != "IHDR" {
			return uncertain()
		}
		if data && tag != "IDAT" {
			closed = true
		}
		switch tag {
		case "IHDR":
			if count != 0 || n != 13 {
				return uncertain()
			}
			b, ok, e := s.read(p+8, n)
			if e != nil {
				return nil, e
			}
			if !ok || !validIHDR(b) {
				return uncertain()
			}
			depth, color = b[8], b[9]
		case "PLTE":
			if data || palette || n == 0 || n > 768 || n%3 != 0 || color == 0 || color == 4 || color == 3 && n/3 > 1<<depth {
				return uncertain()
			}
			palette = true
		case "IDAT":
			if closed || color == 3 && !palette {
				return uncertain()
			}
			data = true
			compressed += n
		case "IEND":
			if n != 0 || !data || compressed == 0 {
				return uncertain()
			}
		default:
			if h[4]&32 == 0 {
				return uncertain()
			}
		}
		sum := crc32.Update(0, crc32.IEEETable, h[4:])
		incomplete := false
		if n != 0 {
			e = v.Read(ctx, c.Span{Offset: off + p + 8, Length: n}, func(piece content.Piece) error {
				if len(piece.Bytes) == 0 {
					incomplete = true
					return nil
				}
				if !incomplete {
					sum = crc32.Update(sum, crc32.IEEETable, piece.Bytes)
				}
				return nil
			})
			if e != nil {
				return nil, e
			}
		}
		crc, present, e := s.read(p+8+n, 4)
		if e != nil {
			return nil, e
		}
		if incomplete || !present {
			gap = true
		} else if sum != be.Uint32(crc) {
			failed = true
		}
		p += 12 + n
		if tag == "IEND" {
			if failed {
				return s.result(p, "failed", "one or more PNG chunk CRCs disagree")
			}
			if gap {
				return s.result(p, "unknown", "PNG boundary known, unavailable bytes prevent full CRC checks")
			}
			return s.result(p, "passed", "PNG envelope through IEND and every stored chunk CRC agree, no pixel decoding")
		}
	}
	return uncertain()
}
