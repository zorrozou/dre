package cluster

import (
	"context"
	"encoding/binary"
	"math/bits"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Bitmap describes the on-disk order of complete integer words. BigEndian
// selects byte order within each word. Order selects the least or most
// significant bit first within the decoded word, independently of the CPU.
type Bitmap struct {
	WordBytes int
	BigEndian bool
	Order     Order
}

// Walk visits maximal equal-bit runs in the first n bits, in bit indices,
// never in byte offsets. The final word may contain padding. Input must
// already be complete and verified by the caller. Neither 0 nor 1 implies
// allocation without the driver's interpretation. An incomplete traversal
// cannot establish the complement as a known range.
func (m Bitmap) Walk(ctx context.Context, raw []byte, n int64, budget int, visit func(first, count int64, set bool) error) error {
	if ctx == nil || visit == nil || n <= 0 || budget <= 0 || m.Order != LSB0 && m.Order != MSB0 {
		return f.ErrRange
	}
	switch m.WordBytes {
	case 1, 2, 4, 8:
	default:
		return f.ErrRange
	}
	width := m.WordBytes * 8
	if (n-1)/int64(width) >= int64(len(raw)/m.WordBytes) {
		return f.ErrRange
	}
	var o binary.ByteOrder = binary.LittleEndian
	if m.BigEndian {
		o = binary.BigEndian
	}
	var first, pos int64
	var last bool
	send := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if budget <= 0 {
			return f.ErrBudget
		}
		budget--
		return visit(first, pos-first, last)
	}
	for i := 0; pos < n; i += m.WordBytes {
		if i%4096 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		var word uint64
		switch m.WordBytes {
		case 1:
			word = uint64(raw[i])
		case 2:
			word = uint64(o.Uint16(raw[i:]))
		case 4:
			word = uint64(o.Uint32(raw[i:]))
		case 8:
			word = o.Uint64(raw[i:])
		}
		if m.Order == MSB0 {
			word = bits.Reverse64(word) >> (64 - width)
		}
		for left := min(int64(width), n-pos); left > 0; {
			set := word&1 != 0
			if pos != 0 && set != last {
				if e := send(); e != nil {
					return e
				}
				first = pos
			}
			last = set
			check := word
			if set {
				check = ^check
			}
			length := min(left, int64(bits.TrailingZeros64(check)))
			word >>= length
			pos += length
			left -= length
		}
	}
	return send()
}
