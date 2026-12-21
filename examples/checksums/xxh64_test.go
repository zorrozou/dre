package checksums_test

import (
	"encoding/binary"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Member order is determined by the format. Incomplete blocks must
// never be accepted solely because the known fragments have a checksum.
func TestXXH64(t *testing.T) {
	h := f.NewXXH64(0)
	if h.Size() != 8 || h.BlockSize() != 32 {
		t.Fatal("shape")
	}
	h.Write([]byte("12"))
	h.Write([]byte("3456789"))
	field := []byte{0x83, 0xae, 0xe6, 0x40, 0xdb, 0x41, 0xb8, 0x8c}
	if h.Sum64() != binary.LittleEndian.Uint64(field) {
		t.Fatalf("%x", h.Sum64())
	}
	h.Reset()
	h.Write([]byte("123456789"))
	if binary.BigEndian.Uint64(h.Sum(nil)) != binary.LittleEndian.Uint64(field) {
		t.Fatal("replay")
	}
}
