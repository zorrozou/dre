package binary

import (
	"bytes"
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// EMFMagic is the format signature inside the first record. The leading
// record type by itself occurs frequently in unrelated binary data.
const EMFMagic = " EMF"

func emfInt(b []byte, at int) int64 { return int64(le.Uint32(b[at:])) }
func emfRound(n int64) int64        { return (n + 3) &^ 3 }

// EMFHeader receives the 48 bytes starting at the signature, not
// the beginning of the candidate. The full checker revalidates both.
func EMFHeader(b []byte) bool {
	if len(b) < 48 || string(b[:4]) != EMFMagic || emfInt(b, 4) != 0x10000 ||
		le.Uint16(b[18:]) != 0 {
		return false
	}
	size, count := emfInt(b, 8), emfInt(b, 12)
	if size%4 != 0 || count < 3 || count > 1<<20 || size < 108+8*(count-2) {
		return false
	}
	for i := 32; i < 48; i += 4 {
		if int32(le.Uint32(b[i:])) <= 0 {
			return false
		}
	}
	return true
}

func emfWhole(h []byte) bool {
	if len(h) < 88 || emfInt(h, 0) != 1 || !EMFHeader(h[40:]) {
		return false
	}
	header, size, records := emfInt(h, 4), emfInt(h, 48), emfInt(h, 52)
	if header < 88 || header > 64<<10 || header%4 != 0 || size < header+20+8*(records-2) {
		return false
	}
	n, off := emfInt(h, 60), emfInt(h, 64)
	if n == 0 {
		if off != 0 {
			return false
		}
		off = header
	} else if n < 2 || emfRound(off+2*n) != header {
		return false
	}
	return off == 88 || off == 100 || off == 108
}

type emfReader struct {
	s         scope
	page      []byte
	pos, skip int64
	err       error
}

// Bounded read-ahead avoids one I/O per primitive. A gap in the
// surrounding page must not suppress evidence from nearby readable
// headers. Never fetch past the declared extent or an approved limit.
func (r *emfReader) field(at, n int64) []byte {
	if r.err != nil || at < 0 || n <= 0 || at > r.s.limit-n {
		return nil
	}
	if r.err = r.s.ctx.Err(); r.err != nil {
		return nil
	}
	if at >= r.pos && at-r.pos <= int64(len(r.page))-n {
		return r.page[at-r.pos : at-r.pos+n]
	}
	if at >= r.skip {
		size := min(r.s.limit-at, max(n, 16<<10))
		b, ok, err := r.s.read(at, size)
		if err != nil {
			r.err = err
			return nil
		}
		if ok {
			r.page = b
			r.pos = at
			return b[:n]
		}
		r.skip = at + size
		if size == n {
			return nil
		}
	}
	b, ok, err := r.s.read(at, n)
	if err != nil {
		r.err = err
	}
	if !ok || err != nil {
		return nil
	}
	return b
}

func emfLayout(header []byte) int64 {
	if !emfWhole(header) || emfInt(header, 4) != int64(len(header)) {
		return 0
	}
	count, off := emfInt(header, 60), emfInt(header, 64)
	if count == 0 {
		off = int64(len(header))
	}
	// Pixel-format and OpenGL extensions require their own parser.
	if off >= 100 && (emfInt(header, 88) != 0 || emfInt(header, 92) != 0 || emfInt(header, 96) != 0) {
		return 0
	}
	if count != 0 {
		desc := header[off : off+count*2]
		if emfInt(desc, len(desc)-4) != 0 {
			return 0
		}
		high := false
		for i := 0; i < len(desc); i += 2 {
			u := le.Uint16(desc[i:])
			if high != (u >= 0xdc00 && u <= 0xdfff) {
				return 0
			}
			high = u >= 0xd800 && u < 0xdc00
		}
		if high {
			return 0
		}
	}
	return off
}

// EMF corroborates record framing. Never replay a drawing, create
// objects, load fonts or interpret escape codes from the input.
func EMF(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "emf")
	if e != nil {
		return nil, e
	}
	s.anchor = 40
	h, ok, e := s.read(0, 88)
	if e != nil || !ok || !emfWhole(h) {
		return nil, e
	}
	header, size, count := emfInt(h, 4), emfInt(h, 48), emfInt(h, 52)
	if size > s.limit {
		return s.short(88)
	}
	s.limit = size
	r := emfReader{s: s}
	uncertain := func() ([]validate.Match, error) {
		if r.err != nil {
			return nil, r.err
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		return s.result(88, "unbounded", "EMF header present, record chain, layout or final length not established")
	}
	full := r.field(0, header)
	if len(full) < 88 || !bytes.Equal(full[:88], h) {
		return uncertain()
	}
	layout := emfLayout(full)
	if layout == 0 {
		return uncertain()
	}
	palette := emfInt(full, 68)
	at := header
	marks := int64(0)
	basic := true
	for i := int64(1); i < count-1; i++ {
		b := r.field(at, 8)
		if b == nil {
			return uncertain()
		}
		k, n := emfInt(b, 0), emfInt(b, 4)
		if n < 8 || n%4 != 0 || n > size-at-20-8*(count-2-i) {
			return uncertain()
		}
		valid, draw := r.record(at, k, n)
		if !valid {
			return uncertain()
		}
		if draw {
			marks++
		}
		switch k {
		case 2, 3, 4, 5, 6, 27, 42, 43, 44, 45, 46, 47, 54, 55, 85, 86, 87, 88, 89:
		default:
			basic = false
		}
		at += n
	}
	n := size - at
	if marks == 0 || n != 20+4*palette {
		return uncertain()
	}
	tail := r.field(at, 16)
	if tail == nil || emfInt(tail, 0) != 14 || emfInt(tail, 4) != n || emfInt(tail, 8) != palette {
		return uncertain()
	}
	offset := emfInt(tail, 12)
	if offset != 16 && (palette != 0 || offset != 0) {
		return uncertain()
	}
	last := r.field(size-4, 4)
	if last == nil {
		return uncertain()
	}
	how := "final record size matches"
	if end := emfInt(last, 0); end != n {
		// Two reproducible writer variants. Do not extend either
		// exception to arbitrary EMF records or directories of objects.
		if !basic || marks < 2 || layout != 108 || palette != 0 || offset != 0 {
			return uncertain()
		}
		handles := le.Uint16(h[56:])
		switch {
		case end == 0 && handles == 0:
			s.codec = "emf-eof-zero"
			how = "nonstandard zero final size, exact shape record chain only"
		case end == size && handles > 0:
			s.codec = "emf-eof-total"
			how = "nonstandard whole-file final size, exact shape record chain only"
		default:
			return uncertain()
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return s.result(size, "structured", fmt.Sprintf("EMF, %d records, %d drawing records, %s, rendering not verified", count, marks, how))
}
