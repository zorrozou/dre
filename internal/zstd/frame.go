// Package zstd reads a bounded, dictionary-free Zstandard frame.
// Format references: RFC 8878 and the Zstandard format specification
// https://github.com/facebook/zstd/blob/dev/doc/zstd_compression_format.md
package zstd

import (
	"context"
	"encoding/binary"
	"errors"

	"github.com/zorrozou/dre/internal/xxh64"
)

const (
	maxUnit   = 1 << 20
	MaxWindow = 8 << 20
	maxBlock  = 128 << 10
	maxBlocks = 4096
)

var errInvalid = errors.New("invalid or unsupported Zstandard frame")

type decoder struct {
	window       int
	recent       [3]int
	huff         huffman
	custom       [3]table
	active       [3]*table
	scratch, out []byte
}

func (d *decoder) buffer(n int) []byte {
	if n > cap(d.scratch) {
		d.scratch = make([]byte, n)
	}
	return d.scratch[:n]
}

// header never sizes a buffer from the declared window. A nonzero
// dictionary identifier needs context which these units don't have.
func (d *decoder) header(p []byte, limit int) (rest []byte, declared int, check bool) {
	if len(p) < 6 || binary.LittleEndian.Uint32(p) != 0xfd2fb528 || p[4]&8 != 0 {
		return nil, 0, false
	}
	flags := p[4]
	p = p[5:]
	single := flags&32 != 0
	if !single {
		base := uint64(1) << (10 + (p[0] >> 3))
		window := base + base/8*uint64(p[0]&7)
		if window > MaxWindow {
			return nil, 0, false
		}
		d.window = int(window)
		p = p[1:]
	}
	did := [4]int{0, 1, 2, 4}[flags&3]
	n := [4]int{0, 2, 4, 8}[flags>>6]
	if n == 0 && single {
		n = 1
	}
	if len(p) < did+n {
		return nil, 0, false
	}
	for _, v := range p[:did] {
		if v != 0 {
			return nil, 0, false
		}
	}
	p = p[did:]
	if n > 0 {
		var size uint64
		for i, b := range p[:n] {
			size |= uint64(b) << (8 * i)
		}
		if n == 2 {
			size += 256
		}
		if size == 0 || size > uint64(limit) {
			return nil, 0, false
		}
		declared = int(size)
		if single {
			d.window = declared
		}
	}
	return p[n:], declared, flags&4 != 0
}

// Decode returns the complete nonempty frame and the number of bytes
// consumed. The container is responsible for validating any trailing
// bytes (for instance sector padding) before exposing the output.
func Decode(ctx context.Context, src []byte, limit int) ([]byte, int, error) {
	return DecodeWindow(ctx, src, limit, 0)
}

// DecodeWindow also checks a smaller window required by a container.
// A zero cap selects the engine ceiling.
func DecodeWindow(ctx context.Context, src []byte, limit, windowCap int) ([]byte, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if len(src) > maxUnit || limit <= 0 || limit > maxUnit {
		return nil, 0, errInvalid
	}
	d := decoder{recent: [3]int{1, 4, 8}}
	p, size, check := d.header(src, limit)
	if p == nil || windowCap < 0 || windowCap > MaxWindow || windowCap > 0 && d.window > windowCap {
		return nil, 0, errInvalid
	}
	if size != 0 {
		limit = size
	}
	blockMax := min(maxBlock, d.window)
	d.out = make([]byte, 0, min(limit, blockMax))
	for block := 0; ; block++ {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if block >= maxBlocks || len(p) < 3 {
			return nil, 0, errInvalid
		}
		header := extract(p, 0, 24)
		kind, n := (header>>1)&3, header>>3
		p = p[3:]
		stored := n
		if kind == 1 {
			stored = 1
		}
		if kind == 3 || n > blockMax || stored > len(p) {
			return nil, 0, errInvalid
		}
		available := min(blockMax, limit-len(d.out))
		if kind == 2 {
			if !d.compressed(p[:stored], available) {
				return nil, 0, errInvalid
			}
		} else {
			if n > available {
				return nil, 0, errInvalid
			}
			if kind == 0 {
				d.out = append(d.out, p[:n]...)
			} else {
				for range n {
					d.out = append(d.out, p[0])
				}
			}
		}
		p = p[stored:]
		if header&1 != 0 {
			break
		}
	}
	if len(d.out) == 0 || size != 0 && len(d.out) != size {
		return nil, 0, errInvalid
	}
	if check {
		if len(p) < 4 || binary.LittleEndian.Uint32(p) != uint32(xxh64.Checksum(d.out)) {
			return nil, 0, errInvalid
		}
		p = p[4:]
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return d.out, len(src) - len(p), nil
}
