package zstd

import (
	"context"
	"encoding/binary"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/xxh64"
)

var (
	ErrDictionary = errors.New("Zstandard frame needs an external dictionary")
	ErrWindow     = errors.New("Zstandard window exceeds decoder limit")
	ErrSize       = errors.New("Zstandard expansion or block limit reached")
	ErrChecksum   = errors.New("Zstandard content checksum mismatch")
)

// Frame describes a single fully decoded stream. A frame without an
// optional checksum provides structural evidence only.
type Frame struct {
	Size     int64
	Checksum bool
}

// CheckFrame consumes one standard frame and stops before any next frame.
// No expanded content is returned. Keep bounded history across block types
// and never reserve a buffer based on the advertised total decoded length.
func CheckFrame(ctx context.Context, r io.Reader, limit int64) (Frame, error) {
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	if limit <= 0 || r == nil {
		return Frame{}, ErrSize
	}
	var raw [18]byte
	if _, err := io.ReadFull(r, raw[:5]); err != nil {
		return Frame{}, err
	}
	size := headerLength(raw[4])
	if _, err := io.ReadFull(r, raw[5:size]); err != nil {
		return Frame{}, err
	}
	h, err := parseHeader(raw[:size])
	if err != nil {
		return Frame{}, err
	}
	if h.size > uint64(limit) {
		return Frame{}, ErrSize
	}
	if h.known {
		limit = int64(h.size)
	}
	d := decoder{window: int(h.window), recent: [3]int{1, 4, 8}}
	blockMax := min(maxBlock, d.window)
	hash := xxh64.New(0)
	var frame Frame
	var payload []byte
	for blocks := 0; ; blocks++ {
		if err := ctx.Err(); err != nil {
			return Frame{}, err
		}
		if blocks >= 1<<20 {
			return Frame{}, ErrSize
		}
		if _, err := io.ReadFull(r, raw[:3]); err != nil {
			return Frame{}, err
		}
		bits := extract(raw[:3], 0, 24)
		kind, n := (bits>>1)&3, bits>>3
		if kind == 3 || n > blockMax {
			return Frame{}, ErrInvalid
		}
		stored := n
		if kind == 1 {
			stored = 1
		}
		if cap(payload) < stored {
			payload = make([]byte, blockMax)
		}
		if stored > cap(payload) {
			return Frame{}, ErrInvalid
		}
		data := payload[:stored]
		if _, err := io.ReadFull(r, data); err != nil {
			return Frame{}, err
		}
		// Keep at most a window of history plus one MiB of new output.
		// Compact in batches rather than copying the whole window per block.
		if len(d.out) > d.window+maxUnit {
			copy(d.out, d.out[len(d.out)-d.window:])
			d.out = d.out[:d.window]
		}
		start := len(d.out)
		available := int(min(int64(blockMax), limit-frame.Size))
		if !d.processBlock(kind, n, data, available) {
			if !h.known && available < blockMax {
				return Frame{}, ErrSize
			}
			return Frame{}, ErrInvalid
		}
		expanded := d.out[start:]
		frame.Size += int64(len(expanded))
		if h.check {
			_, _ = hash.Write(expanded)
		}
		if bits&1 != 0 {
			break
		}
	}
	if h.known && uint64(frame.Size) != h.size {
		return Frame{}, ErrInvalid
	}
	if h.check {
		if _, err := io.ReadFull(r, raw[:4]); err != nil {
			return Frame{}, err
		}
		if binary.LittleEndian.Uint32(raw[:]) != uint32(hash.Sum64()) {
			return Frame{}, ErrChecksum
		}
		frame.Checksum = true
	}
	if e := ctx.Err(); e != nil {
		return Frame{}, e
	}
	return frame, nil
}
