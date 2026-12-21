package binary

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

func GIFHeader(b []byte) bool {
	return len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a")
}

// GIF walks record and sub-block lengths. A trailer byte inside a
// palette, comment, application or compressed payload is just data.
func GIF(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "gif")
	if e != nil {
		return nil, e
	}
	h, ok, e := s.read(0, 13)
	if e != nil || !ok || !GIFHeader(h) {
		return nil, e
	}
	s.codec = string(h[:6])
	uncertain := func() ([]validate.Match, error) {
		return s.result(13, "unbounded", "GIF control block, image sequence or trailer incomplete or unsupported")
	}
	width, height := int(le.Uint16(h[6:])), int(le.Uint16(h[8:]))
	if width == 0 || height == 0 {
		return uncertain()
	}
	global := h[10]&128 != 0
	p := int64(13)
	if global {
		colors := int64(2) << (h[10] & 7)
		if int64(h[11]) >= colors {
			return uncertain()
		}
		p += 3 * colors
	}
	frames := 0
	control := false
	steps := 0
	for steps < 1<<20 {
		steps++
		code, ok, e := s.read(p, 1)
		if e != nil {
			return nil, e
		}
		if !ok {
			return uncertain()
		}
		p++
		image := false
		switch code[0] {
		case 0x3b:
			if frames == 0 || control {
				return uncertain()
			}
			return s.result(p, "structured", "GIF screen, image blocks, sub-block lengths and trailer agree, no LZW decode")
		case 0x2c:
			desc, ok, e := s.read(p, 9)
			if e != nil {
				return nil, e
			}
			if !ok {
				return uncertain()
			}
			x, y, w, h := int(le.Uint16(desc)), int(le.Uint16(desc[2:])), int(le.Uint16(desc[4:])), int(le.Uint16(desc[6:]))
			flags := desc[8]
			if w < 1 || h < 1 || x+w > width || y+h > height || flags&24 != 0 {
				return uncertain()
			}
			p += 9
			if flags&128 != 0 {
				p += int64(6) << (flags & 7)
			} else if !global {
				return uncertain()
			}
			minCode, ok, e := s.read(p, 1)
			if e != nil {
				return nil, e
			}
			if !ok || minCode[0] < 2 || minCode[0] > 8 {
				return uncertain()
			}
			p++
			image = true
			frames++
			control = false
		case 0x21:
			label, ok, e := s.read(p, 1)
			if e != nil {
				return nil, e
			}
			if !ok {
				return uncertain()
			}
			p++
			switch label[0] {
			case 0xf9:
				b, ok, e := s.read(p, 6)
				if e != nil {
					return nil, e
				}
				if control || !ok || b[0] != 4 || b[5] != 0 || b[1]&0xe0 != 0 {
					return uncertain()
				}
				control = true
				p += 6
				continue
			case 0xff, 1:
				n, ok, e := s.read(p, 1)
				if e != nil {
					return nil, e
				}
				if !ok || label[0] == 0xff && n[0] != 11 || label[0] == 1 && n[0] != 12 {
					return uncertain()
				}
				if label[0] == 1 {
					control = false
				}
				p += 1 + int64(n[0])
			case 0xfe:
			default:
				return uncertain()
			}
		default:
			return uncertain()
		}
		any := false
		for {
			steps++
			if steps > 1<<20 {
				return uncertain()
			}
			n, ok, e := s.read(p, 1)
			if e != nil {
				return nil, e
			}
			if !ok {
				return uncertain()
			}
			p++
			if n[0] == 0 {
				break
			}
			if int64(n[0]) > s.limit-p {
				return uncertain()
			}
			any = true
			p += int64(n[0])
		}
		if image && !any {
			return uncertain()
		}
	}
	return uncertain()
}
