package binary

import (
	"context"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/lz4"
	"github.com/zorrozou/dre/internal/validate"
	"github.com/zorrozou/dre/internal/zstd"
)

const ZstdMagic = "\x28\xb5\x2f\xfd"

func Zstd(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return frameCheck(ctx, v, off, q, "zstd", ZstdMagic, "Zstandard")
}

const LZ4Magic = lz4.Magic

func LZ4(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return frameCheck(ctx, v, off, q, "lz4", LZ4Magic, "LZ4")
}

func frameCheck(ctx context.Context, v content.View, off int64, q c.Request, codec, magic, label string) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, codec)
	if e != nil {
		return nil, e
	}
	if q.MaxExpanded < 1 {
		return nil, c.ErrRange
	}
	h, ok, e := s.read(0, 4)
	if e != nil || !ok || string(h) != magic {
		return nil, e
	}
	in, e := content.NewStream(ctx, v, c.Span{Offset: off, Length: s.limit})
	if e != nil {
		return nil, e
	}
	var checksum, blockCheck bool
	if codec == "lz4" {
		var f lz4.Frame
		f, e = lz4.CheckFrame(ctx, in, q.MaxExpanded)
		checksum, blockCheck = f.ContentChecksum, f.BlockChecksum
	} else {
		var f zstd.Frame
		f, e = zstd.CheckFrame(ctx, in, q.MaxExpanded)
		checksum = f.Checksum
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := max(int64(4), in.Position()-off)
	switch {
	case e == nil && checksum:
		return s.result(n, "passed", "one "+label+" frame with matching content checksum")
	case e == nil && blockCheck:
		return s.result(n, "structured", "all stored LZ4 blocks have matching checksums, no checksum of ordered content")
	case e == nil:
		return s.result(n, "structured", "complete "+label+" frame decoded without a content checksum")
	case errors.Is(e, content.ErrGap):
		return s.result(n, "unbounded", "unavailable part of "+label+" frame")
	case errors.Is(e, io.EOF), errors.Is(e, io.ErrUnexpectedEOF):
		return s.result(n, "unbounded", "incomplete "+label+" frame or record limit reached")
	case errors.Is(e, zstd.ErrDictionary), errors.Is(e, zstd.ErrSize), errors.Is(e, zstd.ErrWindow), errors.Is(e, lz4.ErrDictionary), errors.Is(e, lz4.ErrLimit):
		return s.result(n, "unbounded", e.Error())
	case errors.Is(e, zstd.ErrInvalid), errors.Is(e, zstd.ErrChecksum), errors.Is(e, lz4.ErrInvalid), errors.Is(e, lz4.ErrHeader), errors.Is(e, lz4.ErrBlock), errors.Is(e, lz4.ErrContent):
		return s.result(n, "failed", e.Error())
	default:
		return nil, e
	}
}
