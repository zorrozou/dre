package binary

import (
	"context"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
	"github.com/zorrozou/dre/internal/zstd"
)

const ZstdMagic = "\x28\xb5\x2f\xfd"

func Zstd(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "zstd")
	if e != nil {
		return nil, e
	}
	if q.MaxExpanded < 1 {
		return nil, c.ErrRange
	}
	h, ok, e := s.read(0, 4)
	if e != nil || !ok || string(h) != ZstdMagic {
		return nil, e
	}
	in, e := content.NewStream(ctx, v, c.Span{Offset: off, Length: s.limit})
	if e != nil {
		return nil, e
	}
	frame, e := zstd.CheckFrame(ctx, in, q.MaxExpanded)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := max(int64(4), in.Position()-off)
	switch {
	case e == nil && frame.Checksum:
		return s.result(n, "passed", "one Zstandard frame with matching content checksum")
	case e == nil:
		return s.result(n, "structured", "complete Zstandard frame decoded without a content checksum")
	case errors.Is(e, content.ErrGap):
		return s.result(n, "unbounded", "unavailable part of Zstandard frame")
	case errors.Is(e, io.EOF), errors.Is(e, io.ErrUnexpectedEOF):
		return s.result(n, "unbounded", "incomplete Zstandard frame or record limit reached")
	case errors.Is(e, zstd.ErrDictionary), errors.Is(e, zstd.ErrSize), errors.Is(e, zstd.ErrWindow):
		return s.result(n, "unbounded", e.Error())
	case errors.Is(e, zstd.ErrInvalid), errors.Is(e, zstd.ErrChecksum):
		return s.result(n, "failed", e.Error())
	default:
		return nil, e
	}
}
