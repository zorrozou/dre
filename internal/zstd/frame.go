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

var ErrInvalid = errors.New("invalid Zstandard frame")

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

// header describes only the bytes needed to decode a frame. No memory is
// allocated from a length found on disk.
type header struct {
	length int
	size   uint64
	known  bool
	check  bool
	window uint64
}

func widths(flags byte) (dictionary, size, window int) {
	dictionary = [4]int{0, 1, 2, 4}[flags&3]
	size = [4]int{0, 2, 4, 8}[flags>>6]
	if flags&32 == 0 {
		window = 1
	} else if size == 0 {
		size = 1
	}
	return
}

func headerLength(flags byte) int {
	d, s, w := widths(flags)
	return 5 + d + s + w
}

func parseHeader(p []byte) (header, error) {
	if len(p) < 5 || binary.LittleEndian.Uint32(p) != 0xfd2fb528 || p[4]&8 != 0 {
		return header{}, ErrInvalid
	}
	flags := p[4]
	did, n, w := widths(flags)
	h := header{length: headerLength(flags), known: n > 0, check: flags&4 != 0}
	if len(p) < h.length {
		return header{}, ErrInvalid
	}
	p = p[5:]
	if w != 0 {
		base := uint64(1) << (10 + (p[0] >> 3))
		h.window = base + base/8*uint64(p[0]&7)
		p = p[1:]
	}
	for _, b := range p[:did] {
		if b != 0 {
			return header{}, ErrDictionary
		}
	}
	p = p[did:]
	for i, b := range p[:n] {
		h.size |= uint64(b) << (8 * i)
	}
	if n == 2 {
		h.size += 256
	}
	if w == 0 {
		h.window = h.size
	}
	if h.window > MaxWindow {
		return header{}, ErrWindow
	}
	return h, nil
}

// The filesystem unit interface requires a nonempty, small result.
func (d *decoder) header(p []byte, limit int) (rest []byte, declared int, check bool) {
	h, err := parseHeader(p)
	if err != nil || h.known && h.size == 0 || h.size > uint64(limit) {
		return nil, 0, false
	}
	d.window = int(h.window)
	return p[h.length:], int(h.size), h.check
}

// processBlock appends at most available decoded bytes and carries the
// frame's code tables and recent offsets into the following block.
func (d *decoder) processBlock(kind, n int, stored []byte, available int) bool {
	if kind == 2 {
		return d.compressed(stored, available)
	}
	if n > available {
		return false
	}
	if kind == 0 {
		d.out = append(d.out, stored...)
	} else {
		for range n {
			d.out = append(d.out, stored[0])
		}
	}
	return true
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
		return nil, 0, ErrInvalid
	}
	d := decoder{recent: [3]int{1, 4, 8}}
	p, size, check := d.header(src, limit)
	if p == nil || windowCap < 0 || windowCap > MaxWindow || windowCap > 0 && d.window > windowCap {
		return nil, 0, ErrInvalid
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
			return nil, 0, ErrInvalid
		}
		header := extract(p, 0, 24)
		kind, n := (header>>1)&3, header>>3
		p = p[3:]
		stored := n
		if kind == 1 {
			stored = 1
		}
		if kind == 3 || n > blockMax || stored > len(p) {
			return nil, 0, ErrInvalid
		}
		available := min(blockMax, limit-len(d.out))
		if !d.processBlock(kind, n, p[:stored], available) {
			return nil, 0, ErrInvalid
		}
		p = p[stored:]
		if header&1 != 0 {
			break
		}
	}
	if len(d.out) == 0 || size != 0 && len(d.out) != size {
		return nil, 0, ErrInvalid
	}
	if check {
		if len(p) < 4 || binary.LittleEndian.Uint32(p) != uint32(xxh64.Checksum(d.out)) {
			return nil, 0, ErrInvalid
		}
		p = p[4:]
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return d.out, len(src) - len(p), nil
}
