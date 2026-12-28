package lz4

import (
	"context"
	"encoding/binary"
)

// Block appends one raw LZ4 block to a caller-supplied history.
// Only the newest 64 KiB are accepted. The spare capacity is the
// maximum output and is never exceeded. Input and output must not alias.
func Block(ctx context.Context, stored, dst []byte) ([]byte, error) {
	if ctx == nil || len(stored) == 0 || len(stored) > maxBlock || len(dst) > history || cap(dst)-len(dst) > maxBlock {
		return nil, ErrInvalid
	}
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
				return 0, ErrLimit
			}
			if v != 255 {
				return n, nil
			}
		}
		return 0, ErrInvalid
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
		if n > len(stored)-at {
			return nil, ErrInvalid
		}
		if n > cap(dst)-len(dst) {
			return nil, ErrLimit
		}
		dst = append(dst, stored[at:at+n]...)
		at += n
		if at == len(stored) {
			if last >= 0 && (n < 5 || len(dst)-last < 12) {
				return nil, ErrInvalid
			}
			return dst, ctx.Err()
		}
		if len(stored)-at < 2 {
			return nil, ErrInvalid
		}
		distance := int(binary.LittleEndian.Uint16(stored[at:]))
		at += 2
		last = len(dst)
		if distance == 0 || distance > last {
			return nil, ErrInvalid
		}
		length, e := readLen(int(tag & 15))
		if e != nil {
			return nil, e
		}
		length += 4
		if length > cap(dst)-last {
			return nil, ErrLimit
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
	return nil, ErrInvalid
}
