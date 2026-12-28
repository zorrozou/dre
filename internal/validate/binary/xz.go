package binary

import (
	"context"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/lzma"
	"github.com/zorrozou/dre/internal/validate"
	"github.com/zorrozou/dre/internal/xz"
)

const (
	XZMagic = xz.Magic
	LZMA8   = "\x5d\x00\x00\x80\x00"
	LZMA16  = "\x5d\x00\x00\x00\x01"
)

// LZMA-Alone has no format magic or checksum. Restrict automatic discovery
// to the two registered properties and a plausible first range-code byte.
func LZMAHeader(h []byte) bool {
	if len(h) < 14 || h[13] != 0 {
		return false
	}
	if string(h[:5]) != LZMA8 && string(h[:5]) != LZMA16 {
		return false
	}
	return lzma.Possible(h)
}
func XZ(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return compressedMember(ctx, v, off, q, "xz")
}
func LZMA(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return compressedMember(ctx, v, off, q, "lzma")
}

func compressedMember(ctx context.Context, v content.View, off int64, q c.Request, kind string) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, kind)
	if e != nil {
		return nil, e
	}
	if q.MaxExpanded < 1 {
		return nil, c.ErrRange
	}
	size := int64(len(XZMagic))
	if kind == "lzma" {
		size = 14
	}
	b, ok, e := s.read(0, size)
	if e != nil || !ok {
		return nil, e
	}
	if kind == "lzma" && !LZMAHeader(b) || kind == "xz" && string(b) != XZMagic {
		return nil, nil
	}
	in, e := content.NewStream(ctx, v, c.Span{Offset: off, Length: s.limit})
	if e != nil {
		return nil, e
	}
	if kind == "lzma" {
		var plain int64
		plain, e = lzma.Alone(ctx, in, nil, q.MaxExpanded)
		if e == nil {
			if plain == 0 && le.Uint64(b[5:]) == 0 && in.Position()-off == 18 {
				return s.result(18, "unbounded", "empty markerless LZMA header is too ambiguous")
			}
			return s.result(in.Position()-off, "structured", "one decoded LZMA-Alone member, no content checksum")
		}
	} else {
		var stream xz.Stream
		stream, e = xz.Decode(ctx, in, nil, q.MaxExpanded)
		if e == nil {
			if stream.Check == 0 || stream.Blocks == 0 {
				return s.result(stream.Stored, "structured", "XZ index and framing agree; no checked payload blocks")
			}
			return s.result(stream.Stored, "passed", "XZ block content checks, sizes, index and footer agree")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := max(size, in.Position()-off)
	switch {
	case errors.Is(e, content.ErrGap), errors.Is(e, io.EOF), errors.Is(e, io.ErrUnexpectedEOF):
		return s.result(n, "unbounded", "incomplete compressed member, gap or record limit")
	case errors.Is(e, lzma.ErrLimit), errors.Is(e, xz.ErrUnsupported), errors.Is(e, lzma.ErrUnsupported):
		return s.result(n, "unbounded", e.Error())
	case errors.Is(e, lzma.ErrData), errors.Is(e, xz.ErrData), errors.Is(e, xz.ErrCheck):
		return s.result(n, "failed", e.Error())
	default:
		return nil, e
	}
}
