// Package xz validates one XZ stream. The stream boundary is determined
// by decoding its blocks, checking the index and consuming a matching footer.
// Format: https://tukaani.org/xz/xz-file-format.txt
package xz

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"
)

const Magic = "\xfd7zXZ\x00"

var (
	ErrData        = errors.New("inconsistent XZ structure")
	ErrCheck       = errors.New("XZ checksum mismatch")
	ErrUnsupported = errors.New("unsupported XZ filter or check")
	le             = binary.LittleEndian
)

type input struct {
	src      io.ByteReader
	consumed int64
}

func (in *input) ReadByte() (byte, error) {
	b, e := in.src.ReadByte()
	if e == nil {
		in.consumed++
	}
	return b, e
}
func (in *input) take(n int) ([]byte, error) {
	b := make([]byte, n)
	for i := range b {
		x, e := in.ReadByte()
		if e != nil {
			return nil, e
		}
		b[i] = x
	}
	return b, nil
}

// Non-minimal variable-length integers must be rejected as well as
// values that fail to terminate within the allowed 63 bits.
func vli(src io.ByteReader) (int64, error) {
	var n int64
	for shift := 0; shift < 63; shift += 7 {
		b, e := src.ReadByte()
		if e != nil {
			return 0, e
		}
		if b == 0 && shift > 0 {
			return 0, ErrData
		}
		n |= int64(b&127) << shift
		if b < 128 {
			return n, nil
		}
	}
	return 0, ErrData
}

type block struct {
	dict              uint32
	compressed, plain int64
	delta             []int
}

func properties(b []byte) (block, error) {
	var h block
	if len(b) < 8 || len(b) > 1024 || len(b) != (int(b[0])+1)*4 || b[1]&0x3c != 0 {
		return h, ErrData
	}
	end := len(b) - 4
	if crc32.ChecksumIEEE(b[:end]) != le.Uint32(b[end:]) {
		return h, ErrCheck
	}
	r := bytes.NewReader(b[2:end])
	h.compressed, h.plain = -1, -1
	if b[1]&64 != 0 {
		n, e := vli(r)
		if e != nil || n == 0 {
			return h, ErrData
		}
		h.compressed = n
	}
	if b[1]&128 != 0 {
		n, e := vli(r)
		if e != nil {
			return h, ErrData
		}
		h.plain = n
	}
	for left := int(b[1] & 3); left >= 0; left-- {
		id, e := vli(r)
		if e != nil {
			return h, ErrData
		}
		size, e := vli(r)
		if e != nil || size > int64(r.Len()) {
			return h, ErrData
		}
		if left > 0 && id != 3 || left == 0 && id != 0x21 {
			return h, ErrUnsupported
		}
		if size != 1 {
			return h, ErrData
		}
		prop, _ := r.ReadByte()
		if left > 0 {
			h.delta = append(h.delta, int(prop)+1)
		} else {
			if prop > 40 {
				return h, ErrData
			}
			h.dict = math.MaxUint32
			if prop != 40 {
				h.dict = uint32(2+prop%2) << (11 + prop/2)
			}
		}
	}
	for r.Len() > 0 {
		if x, _ := r.ReadByte(); x != 0 {
			return h, ErrData
		}
	}
	return h, nil
}
