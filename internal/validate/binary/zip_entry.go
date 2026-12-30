package binary

import (
	"bytes"
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const ZIPLocal = "PK\x03\x04"

// A local record is a different recovery unit from a complete archive.
// It has no authenticated path or association with a central directory.
func ZIPEntryHeader(b []byte) bool {
	if len(b) < 30 || string(b[:4]) != ZIPLocal || le.Uint16(b[26:]) == 0 {
		return false
	}
	flags, method := le.Uint16(b[6:]), le.Uint16(b[8:])
	version := le.Uint16(b[4:])
	if version < 10 || version > 63 || flags & ^uint16(0x80e) != 0 {
		return false
	}
	return method == 0 && flags&14 == 0 || method == 8 && version >= 20
}

// ZIPEntry recovers the exact original local header and packed bytes,
// including the verified data descriptor where present.
// Reject an unverified size even when fragments have been requested.
// Names stay inside the source bytes and never select output paths.
func ZIPEntry(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return zipEntry(ctx, v, off, q, nil)
}

func zipEntry(ctx context.Context, v content.View, off int64, q c.Request, out *bytes.Buffer) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "zip-entry")
	if e != nil {
		return nil, e
	}
	h, ok, e := s.read(0, 30)
	if e != nil || !ok || !ZIPEntryHeader(h) {
		return nil, e
	}
	nameLen := int64(le.Uint16(h[26:]))
	n := nameLen + int64(le.Uint16(h[28:]))
	rest, ok, e := s.read(30, n)
	if e != nil {
		return nil, e
	}
	if !ok || bytes.IndexByte(rest[:nameLen], 0) >= 0 {
		return s.result(30, "unbounded", "ZIP local name or extra fields incomplete or invalid")
	}
	z, ok := zipSizes(rest[nameLen:], le.Uint32(h[22:]), le.Uint32(h[18:]), 0, 0)
	if !ok {
		return s.result(30, "unbounded", "ZIP local size fields invalid")
	}
	z.method, z.flags, z.crc = le.Uint16(h[8:]), le.Uint16(h[6:]), le.Uint32(h[14:])
	z.data = 30 + n
	if out != nil && z.plain > uint64(q.MaxExpanded) {
		return nil, c.ErrBudget
	}
	if z.flags&8 != 0 {
		return s.zipStreaming(z, h, q.MaxExpanded, out)
	}
	if z.packed == 0 || z.plain == 0 || z.packed > uint64(s.limit-z.data) || q.MaxExpanded <= 0 || z.plain > uint64(q.MaxExpanded) {
		return s.result(30, "unbounded", "ZIP local nonempty payload unavailable or exceeds the declared limit")
	}
	state, _, e := s.checkZIP([]zipFile{z}, q.MaxExpanded, out)
	if e != nil {
		return nil, e
	}
	if state == "failed" {
		return s.result(30, state, "ZIP local record checksum, size or compressed stream mismatch")
	}
	if state != "passed" {
		return s.result(30, "unbounded", "ZIP local data incomplete or unverified")
	}
	return s.result(z.data+int64(z.packed), "passed", "ZIP local payload CRC32 and both lengths checked. Archive membership and names unverified")
}
