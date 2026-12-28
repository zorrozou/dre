package content

import (
	"context"
	"errors"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/lz4"
)

// decodeLZ4 accepts one independent raw block, no frame or dictionary.
// All lengths are bounded by the caller's checked logical size. A match
// can repeat its own beginning when it extends beyond the history window.
func decodeLZ4(ctx context.Context, stored []byte, limit int64) ([]byte, error) {
	if ctx == nil || len(stored) == 0 || len(stored) > MaxUnit || limit < 1 || limit > MaxUnit {
		return nil, c.ErrRange
	}
	out, e := lz4.Block(ctx, stored, make([]byte, 0, int(limit)))
	if errors.Is(e, lz4.ErrInvalid) || errors.Is(e, lz4.ErrLimit) || e == nil && len(out) == 0 {
		return nil, c.ErrCorrupt
	}
	return out, e
}
