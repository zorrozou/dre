package binary

import (
	"bytes"
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// MaxZIPEntryBytes caps each in-memory record and its expanded result.
// Scanning does not request a buffer and retains its own plan limits.
const MaxZIPEntryBytes = 64 << 20

// DecodeZIPEntry validates the exact record while collecting its contents
// privately. Do not expose even a prefix until the final CRC, length and
// descriptor have been checked. No archive filename escapes this function.
func DecodeZIPEntry(ctx context.Context, record []byte, maxExpanded int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if maxExpanded <= 0 || maxExpanded > MaxZIPEntryBytes {
		return nil, c.ErrRange
	}
	if len(record) > MaxZIPEntryBytes {
		return nil, c.ErrBudget
	}
	if len(record) < 30 {
		return nil, c.ErrCorrupt
	}
	n := int64(len(record))
	v, err := content.NewSource(bytes.NewReader(record), "record", c.ViewDescriptor{ID: "record", Read: c.Span{Length: n}}, nil, 32<<10, 0)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	hits, err := zipEntry(ctx, v, 0, c.Request{MaxRecord: n, MaxExpanded: maxExpanded}, &out)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if len(hits) != 1 || hits[0].Result != "passed" || hits[0].End != n || out.Len() == 0 || int64(out.Len()) > maxExpanded {
		return nil, c.ErrCorrupt
	}
	return out.Bytes(), nil
}
