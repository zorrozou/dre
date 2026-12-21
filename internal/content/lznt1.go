package content

import (
	"context"
	"encoding/binary"
	"math/bits"

	c "github.com/zorrozou/dre/internal/contracts"
)

// LZNT1 is specified in Microsoft MS-XCA section 2.5.
// References are relative to this 4 KiB chunk. A match may overlap its
// own source, so a single copy on overlapping slices would be incorrect.
func lzChunk(block []byte, out []byte, limit int) ([]byte, error) {
	const chunk = 4096
	start := len(out)
	for len(block) > 0 {
		flags := block[0]
		block = block[1:]
		if len(block) == 0 {
			return nil, c.ErrCorrupt
		}
		for i := 0; i < 8 && len(block) > 0; i++ {
			pos := len(out) - start
			if pos >= chunk || len(out) >= limit {
				return nil, c.ErrCorrupt
			}
			if flags&(1<<uint(i)) == 0 {
				out = append(out, block[0])
				block = block[1:]
				continue
			}
			if len(block) < 2 || pos == 0 {
				return nil, c.ErrCorrupt
			}
			token := int(binary.LittleEndian.Uint16(block))
			block = block[2:]
			shift := 16 - max(4, bits.Len(uint(pos-1)))
			back := 1 + (token >> shift)
			n := 3 + (token & ((1 << shift) - 1))
			if back > pos || n > chunk-pos || n > limit-len(out) {
				return nil, c.ErrCorrupt
			}
			for k := 0; k < n; k++ {
				out = append(out, out[len(out)-back])
			}
		}
	}
	if start == len(out) {
		return nil, c.ErrCorrupt
	}
	return out, nil
}

// Padding and the declared output interval are checked by the unit reader.
// Finish the complete stream before exposing a requested slice to the caller.
func lznt1(ctx context.Context, stored []byte, size int64) ([]byte, int64, error) {
	if size <= 0 || size > MaxUnit || len(stored) == 0 || len(stored) > MaxUnit {
		return nil, 0, c.ErrRange
	}
	out := make([]byte, 0, int(size))
	for len(stored) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if len(stored) < 2 || binary.LittleEndian.Uint16(stored) == 0 {
			break
		}
		if len(out)%4096 != 0 || len(out) >= int(size) {
			return nil, 0, c.ErrCorrupt
		}
		header := binary.LittleEndian.Uint16(stored)
		length := 1 + int(header&0x0fff)
		if header&0x7000 != 0x3000 || length > len(stored)-2 {
			return nil, 0, c.ErrCorrupt
		}
		payload := stored[2 : 2+length]
		stored = stored[2+length:]
		if header&0x8000 == 0 {
			if length > int(size)-len(out) {
				return nil, 0, c.ErrCorrupt
			}
			out = append(out, payload...)
			continue
		}
		var err error
		out, err = lzChunk(payload, out, int(size))
		if err != nil {
			return nil, 0, err
		}
	}
	if len(out) == 0 {
		return nil, 0, c.ErrCorrupt
	}
	return out, int64(len(stored)), nil
}
