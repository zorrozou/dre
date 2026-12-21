package zstd

import (
	"encoding/binary"
	"math/bits"
)

type hcode struct {
	symbol, width uint8
}
type huffman struct {
	width   int
	entries [1 << 11]hcode
}

// For compressed weights the FSE description is followed by two
// interleaved states. Both final symbols are implicit at the first
// transition requiring more bits than remain in the stream.
func unpackWeights(src []byte, w *[256]uint8) int {
	var t table
	n, ok := t.readTable(src, 6, 11)
	if !ok {
		return 0
	}
	s := backwards(src[n:])
	state := [2]int{s.read(t.log), s.read(t.log)}
	if s.left < 0 {
		return 0
	}
	for i := 0; i < 254; i++ {
		k := i & 1
		c := t.rows[state[k]]
		w[i] = c.symbol
		if s.left < int(c.width) {
			w[i+1] = t.rows[state[1-k]].symbol
			return i + 2
		}
		state[k] = c.step(&s)
	}
	return 0
}

func (h *huffman) parse(src []byte) int {
	if len(src) < 1 {
		return 0
	}
	header := int(src[0])
	src = src[1:]
	var w [256]uint8
	var n, size int
	if header >= 128 {
		n = header - 127
		size = (n + 1) / 2
		if size > len(src) {
			return 0
		}
		for i := range n {
			w[i] = src[i>>1] >> (4 - 4*(i&1)) & 15
		}
	} else {
		size = header
		if size == 0 || size > len(src) {
			return 0
		}
		n = unpackWeights(src[:size], &w)
		if n == 0 {
			return 0
		}
	}
	// The last symbol is omitted. Its contribution must exactly fill
	// the tree to a power of two, using one nonzero weight.
	sum := 0
	for _, weight := range w[:n] {
		if weight > 11 {
			return 0
		}
		if weight != 0 {
			sum += 1 << (weight - 1)
		}
	}
	depth := bits.Len(uint(sum))
	rest := (1 << depth) - sum
	if depth == 0 || depth > 11 || rest&(rest-1) != 0 {
		return 0
	}
	w[n] = uint8(bits.Len(uint(rest)))
	pos := 0
	for rank := 1; rank <= depth; rank++ {
		for sym, weight := range w[:n+1] {
			if int(weight) != rank {
				continue
			}
			for range 1 << (rank - 1) {
				h.entries[pos] = hcode{uint8(sym), uint8(depth - rank + 1)}
				pos++
			}
		}
		if rank == 1 && (pos < 2 || pos&1 != 0) {
			return 0
		}
	}
	if pos != 1<<depth {
		return 0
	}
	h.width = depth
	return 1 + size
}

func (h *huffman) stream(src, out []byte) bool {
	s := backwards(src)
	if s.left < 0 {
		return false
	}
	for i := range out {
		// Look ahead with zero padding, then consume only real bits.
		width := min(h.width, s.left)
		v := extract(src, s.left-width, width) << (h.width - width)
		code := h.entries[v]
		s.left -= int(code.width)
		if s.left < 0 {
			return false
		}
		out[i] = code.symbol
	}
	return s.left == 0
}

func (h *huffman) decode(src, out []byte, four bool) bool {
	if h.width == 0 {
		return false
	}
	if !four {
		return h.stream(src, out)
	}
	if len(src) < 10 || len(out) < 6 {
		return false
	}
	size := (len(out) + 3) / 4
	data := src[6:]
	for i := range 3 {
		n := int(binary.LittleEndian.Uint16(src[2*i:]))
		if n == 0 || n >= len(data) || !h.stream(data[:n], out[:size]) {
			return false
		}
		out = out[size:]
		data = data[n:]
	}
	return h.stream(data, out)
}

// literals returns the bytes available for sequences and the exact
// start of their section. Reuse is scoped to this frame.
func (d *decoder) literals(src []byte, limit int) ([]byte, []byte, bool) {
	if len(src) < 1 {
		return nil, nil, false
	}
	kind, format := src[0]&3, (src[0]>>2)&3
	if kind < 2 {
		size, n := 1, int(src[0]>>3)
		if format&1 != 0 {
			size = 2 + int(format>>1)
			if len(src) < size {
				return nil, nil, false
			}
			n = extract(src, 4, 8*size-4)
		}
		src = src[size:]
		if n > limit {
			return nil, nil, false
		}
		if kind == 0 {
			if n > len(src) {
				return nil, nil, false
			}
			return src[:n], src[n:], true
		}
		if len(src) == 0 {
			return nil, nil, false
		}
		lit := d.buffer(n)
		for i := range lit {
			lit[i] = src[0]
		}
		return lit, src[1:], true
	}
	size := [4]int{3, 3, 4, 5}[format]
	if len(src) < size {
		return nil, nil, false
	}
	width := 4*size - 2
	n, stored := extract(src, 4, width), extract(src, 4+width, width)
	if n > limit || stored > len(src)-size {
		return nil, nil, false
	}
	block := src[size : size+stored]
	if kind == 2 {
		used := d.huff.parse(block)
		if used == 0 {
			return nil, nil, false
		}
		block = block[used:]
	}
	lit := d.buffer(n)
	if !d.huff.decode(block, lit, format != 0) {
		return nil, nil, false
	}
	return lit, src[size+stored:], true
}
