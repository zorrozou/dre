// Package testkit generates small synthetic codec envelopes with no private input.
// Tests and the built-in self-test use this independent fixture generator.
package testkit

import (
	"encoding/binary"
	"hash/crc32"
)

// Envelope creates a structural CodecUtil fixture, not a searchable Lucene index.
func Envelope(length int) []byte {
	const codec = "Lucene90CompoundData"
	if length < 80 {
		panic("fixture too short")
	}
	b := make([]byte, length)
	copy(b, []byte{0x3f, 0xd7, 0x6c, 0x17, byte(len(codec))})
	p := 5 + copy(b[5:], codec) + 4
	for i := 0; i < 16; i++ {
		b[p+i] = byte(0xa0 + i)
	}
	for i := p + 17; i < length-16; i++ {
		b[i] = byte(i*73 + 19)
	}
	Seal(b)
	return b
}
func Seal(b []byte) {
	n := len(b)
	copy(b[n-16:], []byte{0xc0, 0x28, 0x93, 0xe8, 0, 0, 0, 0})
	binary.BigEndian.PutUint64(b[n-8:], uint64(crc32.ChecksumIEEE(b[:n-8])))
}
