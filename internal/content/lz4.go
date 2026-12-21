package content

import (
	"context"
	"encoding/binary"

	c "github.com/zorrozou/dre/internal/contracts"
)

// decodeLZ4 accepts one independent raw block, no frame or dictionary.
// All lengths are bounded by the caller's checked logical size. A match
// can repeat its own beginning when it extends beyond the history window.
func decodeLZ4(ctx context.Context, stored []byte, limit int64) ([]byte, error) {
	if ctx == nil || len(stored) == 0 || len(stored) > MaxUnit || limit < 1 || limit > MaxUnit {
		return nil, c.ErrRange
	}
	dst := make([]byte, 0, int(limit))
	at, last := 0, -1
	readLen := func(n int) (int, error) {
		if n < 15 {
			return n, nil
		}
		for at < len(stored) {
			if at&4095 == 0 {
				if e := ctx.Err(); e != nil {
					return 0, e
				}
			}
			v := int(stored[at])
			at++
			n += v
			if n > cap(dst)-len(dst) {
				return 0, c.ErrCorrupt
			}
			if v != 255 {
				return n, nil
			}
		}
		return 0, c.ErrCorrupt
	}
	for at < len(stored) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		tag := stored[at]
		at++
		n, e := readLen(int(tag >> 4))
		if e != nil {
			return nil, e
		}
		if n > len(stored)-at || n > cap(dst)-len(dst) {
			return nil, c.ErrCorrupt
		}
		dst = append(dst, stored[at:at+n]...)
		at += n
		if at == len(stored) {
			if len(dst) == 0 || last >= 0 && (n < 5 || len(dst)-last < 12) {
				return nil, c.ErrCorrupt
			}
			return dst, ctx.Err()
		}
		if len(stored)-at < 2 {
			return nil, c.ErrCorrupt
		}
		distance := int(binary.LittleEndian.Uint16(stored[at:]))
		at += 2
		last = len(dst)
		if distance == 0 || distance > last {
			return nil, c.ErrCorrupt
		}
		length, e := readLen(int(tag & 15))
		if e != nil {
			return nil, e
		}
		length += 4
		if length > cap(dst)-last {
			return nil, c.ErrCorrupt
		}
		// Double the known prefix instead of copying one byte at a time.
		start := last - distance
		for length > 0 {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			m := min(length, len(dst)-start)
			dst = append(dst, dst[start:start+m]...)
			length -= m
		}
	}
	return nil, c.ErrCorrupt
}
