// Package binary determines contiguous file boundaries from internal
// lengths. A readable interval is not proof that its payload is intact.
package binary

import (
	"context"
	"encoding/binary"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

var le = binary.LittleEndian
var be = binary.BigEndian

type scope struct {
	ctx        context.Context
	v          content.View
	off, limit int64
	codec      string
	anchor     int64
}

func window(ctx context.Context, v content.View, off int64, q c.Request, codec string) (scope, error) {
	if err := ctx.Err(); err != nil {
		return scope{}, err
	}
	if v == nil || q.MaxRecord < 1 {
		return scope{}, c.ErrRange
	}
	w := v.Descriptor().Read
	if !w.Valid() || off < w.Offset || off >= w.End() {
		return scope{}, c.ErrRange
	}
	return scope{ctx: ctx, v: v, off: off, limit: min(q.MaxRecord, w.End()-off), codec: codec}, nil
}
func (s scope) read(pos, n int64) ([]byte, bool, error) {
	if pos < 0 || n <= 0 || pos > s.limit || n > s.limit-pos {
		return nil, false, nil
	}
	return content.Exact(s.ctx, s.v, s.off+pos, n)
}
func (s scope) result(n int64, outcome, reason string) ([]validate.Match, error) {
	if n < 1 || n > s.limit || n <= s.anchor {
		return nil, c.ErrRange
	}
	return []validate.Match{{End: s.off + n, Anchor: s.anchor, Codec: s.codec, Result: outcome, Reason: reason}}, nil
}
func (s scope) short(n int64) ([]validate.Match, error) {
	return s.result(n, "unbounded", "declared length exceeds record limit or authorized input")
}
func BMPHeader(h []byte) bool {
	if len(h) < 18 || string(h[:2]) != "BM" || le.Uint32(h[6:]) != 0 {
		return false
	}
	dib := le.Uint32(h[14:])
	switch dib {
	case 12, 40, 52, 56, 108, 124:
	default:
		return false
	}
	pixel := le.Uint32(h[10:])
	return pixel >= 14+dib && le.Uint32(h[2:]) > pixel
}

// BMP handles uncompressed, contiguous DIBs. A larger bfSize may include
// unrelated trailing data, so only accept a proven end at the last row.
func BMP(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "bmp")
	if e != nil {
		return nil, e
	}
	h, ok, e := s.read(0, 18)
	if e != nil || !ok || !BMPHeader(h) {
		return nil, e
	}
	total, pixel, dib := int64(le.Uint32(h[2:])), int64(le.Uint32(h[10:])), int64(le.Uint32(h[14:]))
	if total > s.limit {
		return s.short(18)
	}
	b, ok, e := s.read(14, dib)
	if e != nil {
		return nil, e
	}
	if !ok {
		return s.result(18, "unbounded", "unavailable bitmap information header")
	}
	var width, height, bits, colors, entry, declared int64
	var planes uint16
	if dib == 12 {
		width, height, planes, bits, entry = int64(le.Uint16(b[4:])), int64(le.Uint16(b[6:])), le.Uint16(b[8:]), int64(le.Uint16(b[10:])), 3
	} else {
		width, height, planes, bits, entry = int64(int32(le.Uint32(b[4:]))), int64(int32(le.Uint32(b[8:]))), le.Uint16(b[12:]), int64(le.Uint16(b[14:])), 4
		if height < 0 {
			height = -height
		}
		if le.Uint32(b[16:]) != 0 {
			return s.result(14+dib, "unbounded", "compressed or masked DIB not supported")
		}
		declared, colors = int64(le.Uint32(b[20:])), int64(le.Uint32(b[32:]))
	}
	switch bits {
	case 1, 4, 8, 16, 24, 32:
	default:
		return s.result(14+dib, "failed", "unexpected bitmap bit depth")
	}
	if bits <= 8 && colors == 0 {
		colors = 1 << bits
	}
	bytes := total - pixel
	// Division avoids overflow even for a maximal signed width and height.
	stride := ((width*bits + 31) / 32) * 4
	if width < 1 || height < 1 || planes != 1 || colors > 1<<bits || 14+dib+entry*colors > pixel || declared != 0 && declared != bytes || stride > bytes || bytes%stride != 0 || bytes/stride != height {
		return s.result(14+dib, "unbounded", "bitmap pixel layout and file length do not agree")
	}
	return s.result(total, "structured", "DIB fields and padded pixel rows agree with the BMP length, no pixel checksum")
}

const dbMagic = "SQLite format 3\x00"

// SQLite checks the main database header and the root b-tree header of
// sqlite_schema. It neither runs queries nor replays a WAL from the input.
func SQLite(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "sqlite3")
	if e != nil {
		return nil, e
	}
	h, ok, e := s.read(0, 16)
	if e != nil || !ok || string(h) != dbMagic {
		return nil, e
	}
	b, ok, e := s.read(0, 112)
	if e != nil {
		return nil, e
	}
	if !ok {
		return s.result(16, "unbounded", "first page header unavailable")
	}
	size := int64(be.Uint16(b[16:]))
	if size == 1 {
		size = 65536
	}
	pages := int64(be.Uint32(b[28:]))
	if pages == 0 || be.Uint32(b[24:]) != be.Uint32(b[92:]) {
		return s.result(100, "unbounded", "database page count missing or stale")
	}
	usable := size - int64(b[20])
	if size < 512 || size > 65536 || size&(size-1) != 0 || usable < 480 || pages > 0xfffffffe || b[18] < 1 || b[18] > 2 || b[19] < 1 || b[19] > 2 || b[21] != 64 || b[22] != 32 || b[23] != 32 || be.Uint32(b[44:]) > 4 || be.Uint32(b[56:]) > 3 || int64(be.Uint32(b[36:])) >= pages {
		return s.result(100, "failed", "invalid SQLite header parameters")
	}
	total := pages * size
	if total > s.limit {
		return s.short(100)
	}
	header := int64(108)
	if b[100] == 5 {
		header += 4
		child := int64(be.Uint32(b[108:]))
		if child < 2 || child > pages {
			return s.result(112, "failed", "invalid first interior table child")
		}
	} else if b[100] != 13 {
		return s.result(108, "failed", "first page must contain a table b-tree")
	}
	cells := int64(be.Uint16(b[103:]))
	end := int64(be.Uint16(b[105:]))
	if end == 0 {
		end = 65536
	}
	if end > usable || header+2*cells > end || b[107] > 60 {
		return s.result(header, "failed", "invalid first b-tree page layout")
	}
	return s.result(total, "structured", "main database page size, current page count and first table header agree, no WAL replay or page integrity claim")
}
