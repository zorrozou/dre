package binary

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

func riffHeader(h []byte, form string) bool {
	return len(h) >= 12 && string(h[:4]) == "RIFF" && string(h[8:12]) == form
}
func WaveHeader(h []byte) bool { return riffHeader(h, "WAVE") }
func WebPHeader(h []byte) bool { return riffHeader(h, "WEBP") }

func Wave(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return riff(ctx, v, off, q, "WAVE")
}
func WebP(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return riff(ctx, v, off, q, "WEBP")
}

type chunks struct {
	wave            bool
	block           int64
	seen            bool
	extended, alpha bool
	w, h            int64
}

func (x *chunks) acceptAudio(tag string, b []byte, n int64) bool {
	switch tag {
	case "fmt ":
		if x.block != 0 || len(b) < 16 {
			return false
		}
		codec, channels := le.Uint16(b), int64(le.Uint16(b[2:]))
		hz, rate := int64(le.Uint32(b[4:])), int64(le.Uint32(b[8:]))
		block, bits := int64(le.Uint16(b[12:])), int64(le.Uint16(b[14:]))
		if hz == 0 || channels == 0 || block == 0 || bits == 0 || rate == 0 {
			return false
		}
		if n != 16 && (n < 18 || int64(le.Uint16(b[16:])) != n-18) {
			return false
		}
		if codec == 0xfffe {
			if n < 40 || le.Uint16(b[16:]) < 22 || int64(le.Uint16(b[18:])) > bits {
				return false
			}
			if string(b[26:40]) != "\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71" {
				return false
			}
			codec = le.Uint16(b[24:])
		}
		if codec != 1 && codec != 3 || codec == 3 && bits != 32 && bits != 64 || channels*((bits+7)/8) != block || hz*block != rate {
			return false
		}
		x.block = block
	case "data":
		if x.block == 0 || x.seen || n%x.block != 0 {
			return false
		}
		x.seen = true
	}
	return true
}
func u24(b []byte) int64 { return int64(le.Uint16(b)) | int64(b[2])<<16 }

func frameSize(tag string, b []byte, n int64) (w, h int64) {
	switch tag {
	case "VP8 ":
		if len(b) < 10 || b[0]&1 != 0 || string(b[3:6]) != "\x9d\x01\x2a" || u24(b)>>5 > n-10 {
			return
		}
		w, h = int64(le.Uint16(b[6:])&0x3fff), int64(le.Uint16(b[8:])&0x3fff)
	case "VP8L":
		if len(b) < 5 || b[0] != 0x2f || b[4]>>5 != 0 {
			return
		}
		packed := le.Uint32(b[1:])
		w, h = 1+int64(packed&0x3fff), 1+int64(packed>>14&0x3fff)
	}
	return
}

func (x *chunks) acceptImage(tag string, b []byte, n int64, first bool) bool {
	switch tag {
	case "VP8X":
		if !first || n != 10 || le.Uint32(b)&^uint32(0x3e) != 0 {
			return false
		}
		x.w, x.h = 1+u24(b[4:]), 1+u24(b[7:])
		x.extended = true
		// Animation is an envelope with separate frame-local boundaries.
		return b[0]&2 == 0 && x.w*x.h <= 0xffffffff
	case "ANIM", "ANMF":
		return false
	case "ALPH":
		if !x.extended || x.seen || x.alpha || n < 1 {
			return false
		}
		x.alpha = true
	case "VP8 ", "VP8L":
		w, h := frameSize(tag, b, n)
		if x.seen || w == 0 || h == 0 || x.alpha && tag == "VP8L" || x.extended && (w != x.w || h != x.h) {
			return false
		}
		x.seen = true
	default:
		if first {
			return false
		}
	}
	return true
}

func riff(ctx context.Context, v content.View, off int64, q c.Request, form string) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "webp")
	if e != nil {
		return nil, e
	}
	h, ok, e := s.read(0, 12)
	if e != nil || !ok || !riffHeader(h, form) {
		return nil, e
	}
	x := chunks{wave: form == "WAVE"}
	if x.wave {
		s.codec = "wav"
	}
	total := int64(le.Uint32(h[4:])) + 8
	if total > s.limit {
		return s.short(12)
	}
	uncertain := func() ([]validate.Match, error) {
		return s.result(12, "unbounded", "missing, inconsistent or unsupported RIFF chunk layout")
	}
	// Skip payloads once bounded. The catalog checks coverage of the exact
	// proposed interval, including payload bytes not used as metadata here.
	p := int64(12)
	for count := 0; p < total; count++ {
		if count >= 8192 || total-p < 8 {
			return uncertain()
		}
		ch, ok, e := s.read(p, 8)
		if e != nil {
			return nil, e
		}
		if !ok {
			return uncertain()
		}
		kind := string(ch[:4])
		n := int64(le.Uint32(ch[4:]))
		if n > total-p-8 {
			return uncertain()
		}
		data := p + 8
		next := data + n
		var prefix []byte
		take := int64(0)
		if x.wave && kind == "fmt " {
			take = min(n, 40)
		}
		if !x.wave && (kind == "VP8 " || kind == "VP8L" || kind == "VP8X") {
			take = min(n, 10)
		}
		if take > 0 {
			prefix, ok, e = s.read(data, take)
			if e != nil {
				return nil, e
			}
			if !ok {
				return uncertain()
			}
		}
		if x.wave {
			if !x.acceptAudio(kind, prefix, n) {
				return uncertain()
			}
		} else if !x.acceptImage(kind, prefix, n, p == 12) {
			return uncertain()
		}
		if n&1 != 0 {
			if next == total {
				// Common PCM writers omit exactly one final data padding byte.
				if !x.wave || kind != "data" {
					return uncertain()
				}
			} else {
				if !x.wave {
					pad, ok, e := s.read(next, 1)
					if e != nil {
						return nil, e
					}
					if !ok || pad[0] != 0 {
						return uncertain()
					}
				}
				next++
			}
		}
		p = next
	}
	if p != total || !x.seen {
		return uncertain()
	}
	return s.result(total, "structured", "RIFF form, chunk boundaries and payload header agree, no payload checksum")
}
