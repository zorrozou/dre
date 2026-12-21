// Package xxh64 implements the classic 64-bit xxHash checksum.
// https://github.com/Cyan4973/xxHash/blob/dev/doc/xxhash_spec.md
package xxh64

import (
	"encoding/binary"
	"math/bits"
)

const (
	a uint64 = 0x9e3779b185ebca87
	b uint64 = 0xc2b2ae3d27d4eb4f
	c uint64 = 0x165667b19e3779f9
	d uint64 = 0x85ebca77c2b2ae63
	e uint64 = 0x27d4eb2f165667c5
)

type Digest struct {
	seed, length uint64
	lane         [4]uint64
	buf          [32]byte
}

func New(seed uint64) *Digest {
	h := &Digest{seed: seed}
	h.Reset()
	return h
}

func (h *Digest) Reset() {
	s := h.seed
	*h = Digest{seed: s, lane: [4]uint64{s + a + b, s + b, s, s - a}}
}
func (*Digest) Size() int           { return 8 }
func (*Digest) BlockSize() int      { return 32 }
func mix(previous, x uint64) uint64 { return bits.RotateLeft64(previous+x*b, 31) * a }

func (h *Digest) stripe(p []byte) {
	for i, x := range h.lane {
		h.lane[i] = mix(x, binary.LittleEndian.Uint64(p[8*i:]))
	}
}

func (h *Digest) Write(p []byte) (int, error) {
	n, left := len(p), int(h.length&31)
	h.length += uint64(n)
	if left != 0 {
		copied := copy(h.buf[left:], p)
		if left+copied < 32 {
			return n, nil
		}
		h.stripe(h.buf[:])
		p = p[copied:]
	}
	for len(p) >= 32 {
		h.stripe(p)
		p = p[32:]
	}
	copy(h.buf[:], p)
	return n, nil
}

func (h *Digest) Sum64() uint64 {
	x := h.seed + e
	if h.length >= 32 {
		x = 0
		for i, rot := range [...]int{1, 7, 12, 18} {
			x += bits.RotateLeft64(h.lane[i], rot)
		}
		for _, v := range h.lane {
			x = (x^mix(0, v))*a + d
		}
	}
	x += h.length
	tail := h.buf[:h.length&31]
	for len(tail) >= 8 {
		x = bits.RotateLeft64(x^mix(0, binary.LittleEndian.Uint64(tail)), 27)*a + d
		tail = tail[8:]
	}
	if len(tail) >= 4 {
		x = bits.RotateLeft64(x^uint64(binary.LittleEndian.Uint32(tail))*a, 23)*b + c
		tail = tail[4:]
	}
	for _, v := range tail {
		x = bits.RotateLeft64(x^uint64(v)*e, 11) * a
	}
	x = (x ^ (x >> 33)) * b
	x = (x ^ (x >> 29)) * c
	return x ^ (x >> 32)
}
func (h *Digest) Sum(prefix []byte) []byte { return binary.BigEndian.AppendUint64(prefix, h.Sum64()) }

func Checksum(data []byte) uint64 {
	h := New(0)
	_, _ = h.Write(data)
	return h.Sum64()
}
