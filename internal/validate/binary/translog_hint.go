package binary

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// This weak, historical signal is separate from checksummed translog v3.
// It cannot identify a log, its length, its contents or its original owner.
const TranslogHintMagic = "\x00TRC"

func TranslogHint(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	width := q.HintBlockSize
	if width < 512 || width > 65536 || width&(width-1) != 0 {
		return nil, c.ErrRange
	}
	s, err := window(ctx, v, off, q, "legacy-block-hint")
	if err != nil {
		return nil, err
	}
	if s.limit < 4 {
		return nil, nil
	}
	input, err := content.NewStream(ctx, v, c.Span{Offset: off, Length: s.limit})
	if err != nil {
		return nil, err
	}
	scratch := make([]byte, width)
	end := int64(0)
	for width <= s.limit-end {
		if _, err = io.ReadFull(input, scratch); err != nil {
			if errors.Is(err, content.ErrGap) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return nil, err
		}
		if end == 0 && string(scratch[:4]) != TranslogHintMagic {
			return nil, nil
		}
		if len(bytes.Trim(scratch, "\x00")) == 0 {
			break
		}
		end += width
	}
	if end == 0 {
		return s.result(4, "unbounded", "legacy signal without a full readable block")
	}
	return s.result(end, "prefix", "weak legacy marker and nonzero blocks only, type and end unknown, no operation checks, may include unrelated bytes")
}
