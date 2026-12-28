package binary

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// Accepted frames belong to one run. Only claim frame starts reached
// by validated lengths, never arbitrary bytes of a metadata tag.
func PrepareMP3(ctx context.Context, v content.View, starts, _ []int64, q c.Request) (validate.Prepared, error) {
	return prepareRecords(ctx, v, starts, q, mp3Stream)
}

func MP3(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return mp3Stream(ctx, v, off, q, nil)
}

func mp3Stream(ctx context.Context, v content.View, off int64, q c.Request, owned recordSet) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "mp3")
	if e != nil {
		return nil, e
	}
	b, ok, e := s.read(0, 4)
	if e != nil || !ok || !MP3Header(b) {
		return nil, e
	}
	tagged := string(b[:3]) == "ID3"
	var begin int64
	if tagged {
		begin, ok, e = s.id3Length()
		if e != nil {
			return nil, e
		}
		if !ok {
			return nil, nil
		}
	}
	pos := begin
	var count, reservoir int64
	var first mp3Header
	var index mp3Info
	credible := func() bool {
		if index.present {
			return count >= 2
		}
		return count >= 3
	}
	incomplete := func(why string) ([]validate.Match, error) {
		if !credible() {
			return nil, nil
		}
		return s.result(pos, "prefix", why+"; preceding whole Layer III frames only")
	}
	finish := func() ([]validate.Match, error) {
		if !credible() {
			return nil, nil
		}
		if index.frames > 0 && count-1 != index.frames || index.total > 0 && pos-begin != index.total {
			return incomplete("MP3 index length or frame count mismatch")
		}
		// ID3v1 has a fixed 128-byte extent at the end of the file.
		if s.limit-pos >= 3 {
			tag, ok, e := s.read(pos, 3)
			if e != nil {
				return nil, e
			}
			if ok && string(tag) == "TAG" {
				if s.limit-pos < 128 {
					return incomplete("short ID3v1 tag")
				}
				pos += 128
			}
		}
		return s.result(pos, "structured", "consecutive Layer III frames and available length and CRC fields agree; audio not verified")
	}
	for count < 1<<20 {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if index.total != 0 && pos-begin == index.total || index.frames != 0 && count == index.frames+1 {
			return finish()
		}
		if pos == s.limit {
			if pos < v.Descriptor().Read.End()-off {
				return incomplete("MP3 record limit")
			}
			return finish()
		}
		if s.limit-pos < 4 {
			tail, ok, e := s.read(pos, s.limit-pos)
			if e != nil {
				return nil, e
			}
			if !ok || tail[0] == 0xff || s.limit < v.Descriptor().Read.End()-off {
				return incomplete("short MP3 header")
			}
			return finish()
		}
		header, ok, e := s.read(pos, 4)
		if e != nil {
			return nil, e
		}
		if !ok {
			return incomplete("missing MP3 frame header")
		}
		h, ok := layer3(header)
		if !ok {
			if header[0] == 255 && header[1]&0xe6 == 0xe2 {
				return incomplete("invalid MP3 frame fields")
			}
			return finish()
		}
		if count > 0 && (h.rate != first.rate || h.channels != first.channels) {
			return finish()
		}
		if h.length > s.limit-pos {
			return incomplete("truncated MP3 frame")
		}
		details, ok, e := s.read(pos+4, h.offset-4+h.side)
		if e != nil {
			return nil, e
		}
		if !ok {
			return incomplete("unreadable MP3 side information")
		}
		info := details[h.offset-4:]
		back := h.back(info)
		if back > reservoir {
			return incomplete("unavailable MP3 reservoir")
		}
		if h.crc && be.Uint16(details) != mp3CRC(header[2:], info) {
			return incomplete("MP3 frame protection mismatch")
		}
		if count == 0 || back == 0 {
			meta, ok, e := s.mp3Index(pos, h)
			if e != nil {
				return nil, e
			}
			if count > 0 && meta.present {
				return finish()
			}
			if !ok {
				return incomplete("inconsistent MP3 metadata")
			}
			if count == 0 {
				first, index = h, meta
			}
		}
		if index.total > 0 && h.length > index.total-(pos-begin) {
			return incomplete("MP3 frame crosses declared end")
		}
		if pos != 0 {
			owned.claim(s.off + pos)
		}
		reservoir = min(int64(511), reservoir+h.length-h.side-h.offset)
		pos += h.length
		count++
	}
	return incomplete("MP3 frame count limit")
}
