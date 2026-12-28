// Package lzma checks bounded LZMA and LZMA2 streams. It tracks the input
// position exactly so a carver need not assume trailing zeroes or alignment.
package lzma

import (
	"errors"
	"io"
)

var (
	ErrData        = errors.New("invalid LZMA stream")
	ErrLimit       = errors.New("LZMA resource limit")
	ErrUnsupported = errors.New("unsupported LZMA parameters")
)

// A zero value represents equal odds. The models are independent for each
// decision in a tree and each possible history context.
type probability int16
type coder struct {
	src          io.ByteReader
	width, value uint32
	err          error
}

func start(src io.ByteReader) coder {
	c := coder{src: src, width: ^uint32(0)}
	if c.next() != 0 {
		c.err = ErrData
	}
	for i := 0; i < 4; i++ {
		c.value = c.value<<8 | c.next()
	}
	if c.value == c.width && c.err == nil {
		c.err = ErrData
	}
	return c
}
func (c *coder) next() uint32 {
	if c.err != nil {
		return 0
	}
	b, e := c.src.ReadByte()
	if e != nil {
		c.err = e
		return 0
	}
	return uint32(b)
}

func (c *coder) normalize() {
	if c.width < 1<<24 {
		c.width <<= 8
		c.value = c.value<<8 | c.next()
	}
	if c.value >= c.width && c.err == nil {
		c.err = ErrData
	}
}

func (c *coder) bit(p *probability) int {
	odds := uint32(int(*p) + 1024)
	partition := (c.width >> 11) * odds
	b := 0
	if c.value < partition {
		c.width = partition
		*p += probability((2048 - odds) >> 5)
	} else {
		b = 1
		c.width -= partition
		c.value -= partition
		*p -= probability(odds >> 5)
	}
	c.normalize()
	return b
}

func (c *coder) tree(t []probability, depth int) int {
	i := 1
	for k := 0; k < depth; k++ {
		i = i*2 + c.bit(&t[i])
	}
	return i - 1<<depth
}
func (c *coder) reverse(t []probability, depth int) uint32 {
	node := 1
	var value uint32
	for k := 0; k < depth; k++ {
		b := c.bit(&t[node])
		node = node*2 + b
		value |= uint32(b) << k
	}
	return value
}
func (c *coder) direct(n int) uint32 {
	var v uint32
	for k := 0; k < n; k++ {
		v <<= 1
		c.width >>= 1
		if c.value >= c.width {
			v |= 1
			c.value -= c.width
		}
		c.normalize()
	}
	return v
}
