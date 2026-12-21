package zstd

import (
	"encoding/binary"
	"math/bits"
)

// FSE headers grow from the low bit of the first byte. Entropy streams
// end with a marker and are read from there towards the first byte.
// width never exceeds 31. All bit ranges are checked by the caller.
func extract(p []byte, start, width int) int {
	if width == 0 {
		return 0
	}
	p = p[start>>3:]
	var word uint64
	if len(p) >= 8 {
		word = binary.LittleEndian.Uint64(p)
	} else {
		for i, b := range p {
			word |= uint64(b) << (i * 8)
		}
	}
	return int((word >> (start & 7)) & ((1 << width) - 1))
}

type forward struct {
	p   []byte
	pos int
}

func (s *forward) read(n int) int {
	if s.pos < 0 || s.pos+n > len(s.p)*8 {
		s.pos = -1
		return 0
	}
	x := extract(s.p, s.pos, n)
	s.pos += n
	return x
}

type reverse struct {
	p    []byte
	left int
}

func backwards(p []byte) reverse {
	if len(p) == 0 || p[len(p)-1] == 0 {
		return reverse{left: -1}
	}
	return reverse{p: p, left: len(p)*8 - 1 - bits.LeadingZeros8(p[len(p)-1])}
}

func (s *reverse) read(n int) int {
	if s.left < n {
		s.left = -1
		return 0
	}
	s.left -= n
	return extract(s.p, s.left, n)
}
