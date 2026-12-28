package lzma

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
)

// Decode a single range-coded payload. Standalone streams allow a marker
// after a known size; sized LZMA2 chunks must instead end at that size.
func (d *decoder) payload(src io.ByteReader, remaining int64, chunk bool) error {
	c := start(src)
	for c.err == nil {
		if remaining == 0 {
			if c.value == 0 {
				return nil
			}
			if chunk {
				return ErrData
			}
		}
		key := int(d.pos) & d.posMask
		state := d.state
		match := c.bit(&d.matches[state][key])
		if c.err != nil {
			return c.err
		}
		if match == 0 {
			if remaining == 0 {
				return ErrData
			}
			b, e := d.literal(&c)
			if e != nil {
				return e
			}
			if e = d.put(b); e != nil {
				return e
			}
			if remaining > 0 {
				remaining--
			}
			continue
		}
		var n int
		if c.bit(&d.rep[state]) == 0 {
			n = d.newLength.read(&c, key)
			offset := d.distance(&c, n)
			if c.err != nil {
				return c.err
			}
			if offset == ^uint32(0) {
				if chunk || remaining > 0 || c.value != 0 {
					return ErrData
				}
				return nil
			}
			copy(d.offsets[1:], d.offsets[:3])
			d.offsets[0] = offset + 1
			d.state = 7
			if state >= 7 {
				d.state = 10
			}
		} else {
			n = d.repeat(&c, key)
			if c.err != nil {
				return c.err
			}
		}
		if remaining >= 0 {
			if remaining < int64(n) {
				return ErrData
			}
			remaining -= int64(n)
		}
		if e := d.match(d.offsets[0], n); e != nil {
			return e
		}
	}
	return c.err
}

// Alone consumes the 13-byte header and exactly one LZMA member. Bytes
// written before a returned error must be discarded by the caller.
func Alone(ctx context.Context, src io.ByteReader, out io.Writer, limit int64) (int64, error) {
	return alone(ctx, src, out, limit, false)
}

// Possible rejects a demonstrated contradiction in a short prefix. An
// incomplete range code, output limit or unsupported encoding is inconclusive.
func Possible(prefix []byte) bool {
	_, e := alone(context.Background(), bytes.NewReader(prefix[:min(64, len(prefix))]), nil, 512, true)
	return e != ErrData
}

func alone(ctx context.Context, src io.ByteReader, out io.Writer, limit int64, probe bool) (int64, error) {
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	if limit < 0 {
		return 0, ErrLimit
	}
	var header [13]byte
	for i := range header {
		b, e := src.ReadByte()
		if e != nil {
			return 0, e
		}
		header[i] = b
	}
	maxOutput := binary.LittleEndian.Uint64(header[5:])
	size := int64(-1)
	if maxOutput != ^uint64(0) {
		if maxOutput > math.MaxInt64 {
			return 0, ErrLimit
		}
		if !probe && maxOutput > uint64(limit) {
			return 0, ErrLimit
		}
		size = int64(maxOutput)
	}
	d := open(ctx, out, binary.LittleEndian.Uint32(header[1:]), limit)
	if e := d.configure(header[0]); e != nil {
		return 0, e
	}
	d.resetState()
	if e := d.payload(src, size, false); e != nil {
		return 0, e
	}
	return d.total, d.finish()
}
