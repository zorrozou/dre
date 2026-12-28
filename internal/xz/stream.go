package xz

import (
	"bytes"
	"context"
	"hash/crc32"
	"io"

	"github.com/zorrozou/dre/internal/lzma"
)

type Stream struct {
	Blocks        int
	Stored, Plain int64
	Check         byte
}

// The verified block sizes uniquely determine the canonical index. Compare
// its encoding byte-for-byte, then verify the checksum and backward pointer.
func (in *input) index(ctx context.Context, records []record, typ byte) error {
	start := in.consumed - 1
	var scratch [9]byte
	sum := crc32.ChecksumIEEE([]byte{0})
	compare := func(value int64) error {
		n := 0
		for {
			x := byte(value & 127)
			value >>= 7
			if value != 0 {
				x |= 128
			}
			b, e := in.ReadByte()
			if e != nil {
				return e
			}
			if x != b {
				return ErrData
			}
			scratch[n] = x
			n++
			if value == 0 {
				break
			}
		}
		sum = crc32.Update(sum, crc32.IEEETable, scratch[:n])
		return nil
	}
	if e := compare(int64(len(records))); e != nil {
		return e
	}
	for i, r := range records {
		if i&255 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		if e := compare(r.unpadded); e != nil {
			return e
		}
		if e := compare(r.plain); e != nil {
			return e
		}
	}
	for in.consumed%4 != 0 {
		if e := compare(0); e != nil {
			return e
		}
	}
	stored, e := in.take(4)
	if e != nil {
		return e
	}
	if le.Uint32(stored) != sum {
		return ErrCheck
	}
	size := in.consumed - start
	footer, e := in.take(12)
	if e != nil {
		return e
	}
	if footer[10] != 'Y' || footer[11] != 'Z' || footer[8] != 0 || footer[9] != typ || 4*(int64(le.Uint32(footer[4:]))+1) != size {
		return ErrData
	}
	if le.Uint32(footer) != crc32.ChecksumIEEE(footer[4:10]) {
		return ErrCheck
	}
	return nil
}

// Decode stops at the first complete footer, before stream padding and any
// next member. Discard the output on error. Pass nil to validate only.
func Decode(ctx context.Context, src io.ByteReader, dst io.Writer, limit int64) (Stream, error) {
	return DecodeWindow(ctx, src, dst, limit, 0)
}

// DecodeWindow also enforces the maximum dictionary recorded by a
// containing filesystem. A zero window leaves that extra limit unset.
func DecodeWindow(ctx context.Context, src io.ByteReader, dst io.Writer, limit int64, window uint32) (Stream, error) {
	var result Stream
	if e := ctx.Err(); e != nil {
		return result, e
	}
	if limit < 0 {
		return result, lzma.ErrLimit
	}
	in := input{src: src}
	header, e := in.take(12)
	if e != nil {
		return result, e
	}
	if !bytes.Equal(header[:6], []byte(Magic)) || header[6] != 0 || header[7] > 15 {
		return result, ErrData
	}
	if crc32.ChecksumIEEE(header[6:8]) != le.Uint32(header[8:]) {
		return result, ErrCheck
	}
	typ := header[7]
	if _, e = newCheck(typ); e != nil {
		return result, e
	}
	var index []record
	for {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		b, e := in.ReadByte()
		if e != nil {
			return result, e
		}
		if b == 0 {
			break
		}
		if len(index) >= 1<<18 {
			return result, lzma.ErrLimit
		}
		rec, e := in.readBlock(ctx, b, typ, dst, limit-result.Plain, window)
		if e != nil {
			return result, e
		}
		result.Plain += rec.plain
		index = append(index, rec)
	}
	if e = in.index(ctx, index, typ); e != nil {
		return result, e
	}
	result.Blocks = len(index)
	result.Check = typ
	result.Stored = in.consumed
	return result, nil
}
