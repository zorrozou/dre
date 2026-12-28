package content

import (
	"context"
	"encoding/binary"

	c "github.com/zorrozou/dre/internal/contracts"
)

// decodeLZO1X decodes one independent, unversioned LZO1X stream.
// The outer filesystem must provide framing, checksums and the output
// bound. No dictionary, lzop wrapper, LZO-RLE prefix or trailing bytes.
// Encoding reference: https://docs.kernel.org/staging/lzo.html
func decodeLZO1X(ctx context.Context, src []byte, limit int64) ([]byte, error) {
	if ctx == nil || len(src) == 0 || len(src) > MaxUnit || limit < 1 || limit > MaxUnit {
		return nil, c.ErrRange
	}
	return decodeLZO1XBounded(ctx, src, limit)
}

// LZO1XBlock decodes a compressed lzop block with an exact declared size.
// File system callers retain their smaller, independent MaxUnit limit.
func LZO1XBlock(ctx context.Context, src []byte, size int64) ([]byte, error) {
	if ctx == nil || len(src) < 1 || len(src) > 64<<20 || size < 1 || size > 64<<20 {
		return nil, c.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	// Every length extension adds at most 255 output bytes. A small
	// malformed block must not trigger a declared-size allocation.
	if size > int64(len(src))*256+32 {
		return nil, c.ErrCorrupt
	}
	p, e := decodeLZO1XBounded(ctx, src, size)
	if e != nil {
		return nil, e
	}
	if int64(len(p)) != size {
		return nil, c.ErrCorrupt
	}
	return p, nil
}

func decodeLZO1XBounded(ctx context.Context, src []byte, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(src) < 5 || src[0] == 17 {
		return nil, c.ErrCorrupt
	}
	out := make([]byte, 0, int(limit))
	at, state := 0, 0
	literal := func(n int) bool {
		if n > len(src)-at || n > cap(out)-len(out) {
			return false
		}
		out = append(out, src[at:at+n]...)
		at += n
		state = min(n, 4)
		return true
	}
	// Zero length codes extend past the entire direct range. Consume at
	// most one byte per 255 positions remaining in this unit, plus a stop.
	length := func(code, mask, base int) (int, error) {
		if code != 0 {
			return base + code, nil
		}
		n := base + mask
		for at < len(src) && n < cap(out)-len(out) {
			if at&255 == 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
			}
			v := int(src[at])
			at++
			if v != 0 {
				return n + v, nil
			}
			n += 255
		}
		return 0, c.ErrCorrupt
	}
	if src[0] > 17 {
		at++
		if !literal(int(src[0]) - 17) {
			return nil, c.ErrCorrupt
		}
	}
	for at < len(src) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		op := int(src[at])
		at++
		if op < 16 && state == 0 {
			n, e := length(op, 15, 3)
			if e != nil {
				return nil, e
			}
			if !literal(n) {
				return nil, c.ErrCorrupt
			}
			continue
		}
		if at >= len(src) {
			return nil, c.ErrCorrupt
		}
		var distance, count, tail int
		switch {
		case op < 16:
			// A short match changes its history range after a long literal.
			distance = 1 + (op >> 2) + 4*int(src[at])
			at++
			count = 2
			if state == 4 {
				count++
				distance += 2048
			}
			tail = op & 3
		case op >= 64:
			distance = 1 + ((op >> 2) & 7) + 8*int(src[at])
			at++
			count = 1 + (op >> 5)
			tail = op & 3
		default:
			mask := 31
			if op < 32 {
				mask = 7
			}
			n, e := length(op&mask, mask, 2)
			if e != nil {
				return nil, e
			}
			if len(src)-at < 2 {
				return nil, c.ErrCorrupt
			}
			word := int(binary.LittleEndian.Uint16(src[at:]))
			at += 2
			tail = word & 3
			count = n
			distance = 1 + (word >> 2)
			if op < 32 {
				distance = 16384 + (op&8)*2048 + (word >> 2)
				if distance == 16384 {
					if op != 17 || word != 0 || at != len(src) || len(out) == 0 {
						return nil, c.ErrCorrupt
					}
					return out, nil
				}
			}
		}
		if distance > len(out) || count > cap(out)-len(out) {
			return nil, c.ErrCorrupt
		}
		// A match can extend into bytes that it has just produced.
		start := len(out) - distance
		for count > 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			n := min(count, len(out)-start)
			out = append(out, out[start:start+n]...)
			count -= n
		}
		if !literal(tail) {
			return nil, c.ErrCorrupt
		}
	}
	return nil, c.ErrCorrupt
}
