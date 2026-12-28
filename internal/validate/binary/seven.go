package binary

import (
	"context"
	"hash/crc32"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const SevenMagic = "7z\xbc\xaf\x27\x1c"

// storedCRC does not allocate according to an on-disk length. Its callers
// first constrain n to the authorized record. A hole is not a checksum error.
func (s scope) storedCRC(at, n int64) (uint32, bool, error) {
	var sum uint32
	for n > 0 {
		size := min(n, 64<<10)
		b, ok, err := s.read(at, size)
		if err != nil || !ok {
			return 0, false, err
		}
		sum = crc32.Update(sum, crc32.IEEETable, b)
		at += size
		n -= size
	}
	return sum, true, nil
}

// SevenZip bounds one signature header and its declared next header. Neither
// CRC covers the packed payload. A valid boundary is structural evidence only.
// https://7-zip.org/recover.html
func SevenZip(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, err := window(ctx, v, off, q, "7z")
	if err != nil {
		return nil, err
	}
	b, ok, err := s.read(0, 32)
	if err != nil || !ok || string(b[:6]) != SevenMagic {
		return nil, err
	}
	if b[6] != 0 || b[7] > 4 {
		return s.result(8, "unbounded", "unsupported 7z archive version")
	}
	if le.Uint32(b[8:]) != crc32.ChecksumIEEE(b[12:]) {
		return s.result(32, "failed", "7z start header CRC mismatch")
	}
	offset, size, want := le.Uint64(b[12:]), le.Uint64(b[20:]), le.Uint32(b[28:])
	if size == 0 {
		if offset != 0 || want != 0 {
			return s.result(32, "unbounded", "7z next header missing")
		}
		return s.result(32, "structured", "empty 7z signature header with valid start CRC")
	}
	if offset > uint64(s.limit-32) || size > uint64(s.limit-32)-offset {
		return s.short(32)
	}
	start, n := 32+int64(offset), int64(size)
	if n < 2 {
		return s.result(32, "failed", "short 7z next header")
	}
	// Plain header or encoded streams information. Both have an End marker.
	first, ok, err := s.read(start, 1)
	if err != nil {
		return nil, err
	}
	if !ok {
		return s.result(32, "unbounded", "missing 7z next header")
	}
	if first[0] != 1 && first[0] != 0x17 {
		return s.result(32, "unbounded", "unsupported 7z next header type")
	}
	last, ok, err := s.read(start+n-1, 1)
	if err != nil {
		return nil, err
	}
	if !ok {
		return s.result(32, "unbounded", "missing 7z next header terminator")
	}
	if last[0] != 0 {
		return s.result(32, "failed", "invalid 7z next header terminator")
	}
	got, ok, err := s.storedCRC(start, n)
	if err != nil {
		return nil, err
	}
	if !ok {
		return s.result(32, "unbounded", "unreadable 7z next header range")
	}
	if got != want {
		return s.result(32, "failed", "7z next header CRC mismatch")
	}
	return s.result(start+n, "structured", "7z start and next header CRCs and positions agree, packed file contents not checked")
}
