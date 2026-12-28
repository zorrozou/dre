// Package gzip checks exactly one RFC 1952 member at an authorized offset.
// The candidate is the original compressed member. No expanded data is exported.
package gzip

import (
	"compress/flate"
	std "compress/gzip"
	"context"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

func Check(ctx context.Context, v content.View, off, limit, expanded int64) ([]validate.Match, error) {
	bound := v.Descriptor().Read
	if off < bound.Offset || off >= bound.End() || limit < 10 || expanded < 1 {
		return nil, c.ErrRange
	}
	span := c.Span{Offset: off, Length: min(bound.End()-off, limit)}
	if span.Length < 3 {
		return nil, nil
	}
	h, ok, err := content.Exact(ctx, v, off, min(span.Length, 4))
	if err != nil {
		return nil, err
	}
	if !ok || h[0] != 0x1f || h[1] != 0x8b || h[2] != 8 {
		return nil, nil
	}
	s, err := content.NewProbingStream(ctx, v, span)
	if err != nil {
		return nil, err
	}
	result := func(outcome, reason string) ([]validate.Match, error) {
		return []validate.Match{{End: max(s.Position(), off+int64(len(h))), Codec: "gzip", Result: outcome, Reason: reason}}, nil
	}
	if len(h) < 4 {
		return result("unbounded", "truncated gzip flags")
	}
	if h[3]&0xe0 != 0 {
		return result("failed", "reserved gzip flags set")
	}
	reader, err := std.NewReader(s)
	if err == nil {
		reader.Multistream(false)
		defer reader.Close()
		var buf [32 << 10]byte
		var decoded int64
		for {
			if err = ctx.Err(); err != nil {
				return nil, err
			}
			var n int
			n, err = reader.Read(buf[:])
			if int64(n) > expanded-decoded {
				return result("unbounded", "expanded byte limit reached")
			}
			decoded += int64(n)
			if err == io.EOF {
				return result("passed", "one gzip member with matching CRC32 and uncompressed length")
			}
			if err != nil {
				break
			}
			if n == 0 {
				return nil, io.ErrNoProgress
			}
		}
	}
	var corrupt flate.CorruptInputError
	switch {
	case errors.Is(err, content.ErrGap):
		return result("unbounded", "gap before gzip member end")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		if span.End() < bound.End() {
			return result("unbounded", "compressed byte limit reached")
		}
		return result("unbounded", "truncated gzip member")
	case errors.Is(err, std.ErrHeader):
		return result("failed", "invalid gzip header")
	case errors.Is(err, std.ErrChecksum):
		return result("failed", "gzip CRC32 or length mismatch")
	case errors.As(err, &corrupt):
		return result("failed", "invalid deflate data")
	default:
		return nil, err
	}
}
