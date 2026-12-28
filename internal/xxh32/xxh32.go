// Package xxh32 provides the zero-seed xxHash32 digest for LZ4 frames.
// https://github.com/Cyan4973/xxHash/blob/dev/doc/xxhash_spec.md
package xxh32

import (
	"encoding/binary"
	"math/bits"
)

const (
	p1 uint32 = 0x9e3779b1
	p2 uint32 = 0x85ebca77
	p3 uint32 = 0xc2b2ae3d
	p4 uint32 = 0x27d4eb2f
	p5 uint32 = 0x165667b1
)

type Digest struct {
	lanes [4]uint32
	buf   [16]byte
	size  uint64
}

func New() *Digest {
	d := &Digest{lanes: [4]uint32{p1, p2, 0, 0}}
	d.lanes[0] += p2
	d.lanes[3] -= p1
	return d
}

func (d *Digest) stripe(p []byte) {
	for i, v := range d.lanes {
		x := binary.LittleEndian.Uint32(p[i*4:])
		d.lanes[i] = bits.RotateLeft32(v+x*p2, 13) * p1
	}
}

// Update may receive any fragment of a block or decoded content.
func (d *Digest) Update(p []byte) {
	used := int(d.size & 15)
	d.size += uint64(len(p))
	if used > 0 {
		count := copy(d.buf[used:], p)
		if used+count < 16 {
			return
		}
		d.stripe(d.buf[:])
		p = p[count:]
	}
	for len(p) >= 16 {
		d.stripe(p)
		p = p[16:]
	}
	copy(d.buf[:], p)
}

func (d *Digest) Sum32() uint32 {
	x := p5
	if d.size >= 16 {
		x = 0
		for i, s := range [...]int{1, 7, 12, 18} {
			x += bits.RotateLeft32(d.lanes[i], s)
		}
	}
	x += uint32(d.size)
	p := d.buf[:d.size&15]
	for len(p) >= 4 {
		x = bits.RotateLeft32(x+binary.LittleEndian.Uint32(p)*p3, 17) * p4
		p = p[4:]
	}
	for _, v := range p {
		x = bits.RotateLeft32(x+uint32(v)*p5, 11) * p1
	}
	x = (x ^ (x >> 15)) * p2
	x = (x ^ (x >> 13)) * p3
	return x ^ (x >> 16)
}

func Checksum(p []byte) uint32 {
	d := New()
	d.Update(p)
	return d.Sum32()
}
