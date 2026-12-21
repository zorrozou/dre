package content

import (
	"context"
	"encoding/binary"

	c "github.com/zorrozou/dre/internal/contracts"
)

// LZJB has no end marker. Only an authenticated exact output size can
// delimit the last group. Let unitView verify all declared sector padding.
func decodeLZJB(ctx context.Context, b []byte, size int64) ([]byte, int64, error) {
	if e := ctx.Err(); e != nil {
		return nil, 0, e
	}
	if size <= 0 || size > MaxUnit || len(b) == 0 || len(b) > MaxUnit {
		return nil, 0, c.ErrRange
	}
	out := make([]byte, 0, int(size))
	for int64(len(out)) < size {
		if e := ctx.Err(); e != nil {
			return nil, 0, e
		}
		if len(b) == 0 {
			return nil, 0, c.ErrCorrupt
		}
		flags := b[0]
		b = b[1:]
		for bit := range 8 {
			if int64(len(out)) == size {
				break
			}
			if len(b) == 0 {
				return nil, 0, c.ErrCorrupt
			}
			if flags&(1<<bit) == 0 {
				out = append(out, b[0])
				b = b[1:]
				continue
			}
			if len(b) < 2 {
				return nil, 0, c.ErrCorrupt
			}
			token := int(binary.BigEndian.Uint16(b))
			b = b[2:]
			distance, length := token&1023, 3+(token>>10)
			if distance == 0 || distance > len(out) || length > int(size)-len(out) {
				return nil, 0, c.ErrCorrupt
			}
			for range length {
				out = append(out, out[len(out)-distance])
			}
		}
	}
	return out, int64(len(b)), nil
}
