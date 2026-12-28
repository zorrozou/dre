// Package lz4 validates standard LZ4 frames and their raw block encoding.
// https://github.com/lz4/lz4/blob/dev/doc/lz4_Frame_format.md
package lz4

import (
	"context"
	"encoding/binary"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/xxh32"
)

const Magic = "\x04\x22\x4d\x18"
const maxBlock = 4 << 20
const history = 64 << 10

var (
	ErrInvalid    = errors.New("invalid LZ4 frame or block")
	ErrDictionary = errors.New("LZ4 frame requires an external dictionary")
	ErrLimit      = errors.New("LZ4 expansion or block limit reached")
	ErrHeader     = errors.New("LZ4 descriptor checksum mismatch")
	ErrBlock      = errors.New("LZ4 block checksum mismatch")
	ErrContent    = errors.New("LZ4 content checksum mismatch")
)

type Frame struct {
	Size            int64
	ContentChecksum bool
	BlockChecksum   bool
}

func read32(r io.Reader) (uint32, error) {
	var p [4]byte
	_, e := io.ReadFull(r, p[:])
	if e != nil {
		return 0, e
	}
	return binary.LittleEndian.Uint32(p[:]), nil
}

// CheckFrame reads exactly one frame. Per-block checksums cover stored
// bytes, not the order of the decoded blocks. Only the content checksum
// covers the concatenated output.
func CheckFrame(ctx context.Context, r io.Reader, limit int64) (Frame, error) {
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	if r == nil || limit < 1 {
		return Frame{}, ErrLimit
	}
	var desc [15]byte
	var magic [4]byte
	if _, e := io.ReadFull(r, magic[:]); e != nil {
		return Frame{}, e
	}
	if string(magic[:]) != Magic {
		return Frame{}, ErrInvalid
	}
	if _, e := io.ReadFull(r, desc[:2]); e != nil {
		return Frame{}, e
	}
	flags, bd := desc[0], desc[1]
	if flags&0xc2 != 0x40 || bd&0x8f != 0 || bd>>4 < 4 {
		return Frame{}, ErrInvalid
	}
	linked, known := flags&32 == 0, flags&8 != 0
	result := Frame{ContentChecksum: flags&4 != 0, BlockChecksum: flags&16 != 0}
	n := 2
	if known {
		n += 8
	}
	if flags&1 != 0 {
		n += 4
	}
	if _, e := io.ReadFull(r, desc[2:n+1]); e != nil {
		return Frame{}, e
	}
	if byte(xxh32.Checksum(desc[:n])>>8) != desc[n] {
		return Frame{}, ErrHeader
	}
	if flags&1 != 0 {
		return Frame{}, ErrDictionary
	}
	if known {
		total := binary.LittleEndian.Uint64(desc[2:])
		if total > uint64(limit) {
			return Frame{}, ErrLimit
		}
		limit = int64(total)
	}
	blockMax := int(1) << (16 + 2*(int(bd>>4)-4))
	var payload, scratch, prior []byte
	hash := xxh32.New()
	for count := 0; ; count++ {
		if err := ctx.Err(); err != nil {
			return Frame{}, err
		}
		size, err := read32(r)
		if err != nil {
			return Frame{}, err
		}
		if size == 0 {
			break
		}
		if count >= 1<<20 {
			return Frame{}, ErrLimit
		}
		stored := int(size & 0x7fffffff)
		if stored > blockMax {
			return Frame{}, ErrInvalid
		}
		if cap(payload) < stored {
			payload = make([]byte, min(blockMax, max(stored, 2*cap(payload))))
		}
		data := payload[:stored]
		if _, err = io.ReadFull(r, data); err != nil {
			return Frame{}, err
		}
		if result.BlockChecksum {
			sum, err := read32(r)
			if err != nil {
				return Frame{}, err
			}
			if sum != xxh32.Checksum(data) {
				return Frame{}, ErrBlock
			}
		}
		available := int(min(int64(blockMax), limit-result.Size))
		if size>>31 == 0 {
			past := prior[max(0, len(prior)-history):]
			// Each length extension contributes at most 255 bytes. A few
			// compressed bytes cannot request a 4 MiB decode allocation.
			ceiling := len(past) + min(available, stored*256+32)
			if cap(scratch) < ceiling {
				scratch = make([]byte, min(history+blockMax, max(ceiling, 2*cap(scratch))))
			}
			copy(scratch, past)
			out, err := Block(ctx, data, scratch[:len(past):ceiling])
			if err != nil {
				if (known || available == blockMax) && errors.Is(err, ErrLimit) {
					return Frame{}, ErrInvalid
				}
				return Frame{}, err
			}
			data = out[len(past):]
		} else if len(data) > available {
			if !known {
				return Frame{}, ErrLimit
			}
			return Frame{}, ErrInvalid
		}
		if result.ContentChecksum {
			hash.Update(data)
		}
		result.Size += int64(len(data))
		if linked && len(data) > 0 {
			// A short block does not reset dictionary history. Include earlier
			// bytes up to the maximum addressable backwards distance.
			if len(data) >= history {
				prior = append(prior[:0], data[len(data)-history:]...)
			} else {
				if len(prior)+len(data) > 2*history {
					copy(prior, prior[len(prior)-history:])
					prior = prior[:history]
				}
				prior = append(prior, data...)
			}
		}
	}
	if known && result.Size != limit {
		return Frame{}, ErrInvalid
	}
	if result.ContentChecksum {
		sum, err := read32(r)
		if err != nil {
			return Frame{}, err
		}
		if sum != hash.Sum32() {
			return Frame{}, ErrContent
		}
	}
	if e := ctx.Err(); e != nil {
		return Frame{}, e
	}
	return result, nil
}
