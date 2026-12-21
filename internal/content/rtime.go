package content

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
)

// RTIME pairs one literal with a copy length. Its dictionary records
// the byte following the last explicit occurrence of each literal. An
// uninitialized position is zero. Matches can grow from their own output.
// Limit units to the original 16-bit position space.
func decodeRTime(ctx context.Context, src []byte, size int64) ([]byte, error) {
	if size <= 0 || size > 65536 || len(src)%2 != 0 || len(src) == 0 || int64(len(src)) > 2*size {
		return nil, c.ErrCorrupt
	}
	var next [256]int
	out := make([]byte, 0, int(size))
	for i := 0; i < len(src); i += 2 {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		b, n := src[i], int(src[i+1])
		if len(out)+n+1 > cap(out) {
			return nil, c.ErrCorrupt
		}
		p := next[b]
		out = append(out, b)
		next[b] = len(out)
		for j := range n {
			out = append(out, out[p+j])
		}
	}
	if int64(len(out)) != size {
		return nil, c.ErrCorrupt
	}
	return out, nil
}
