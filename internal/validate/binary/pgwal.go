package binary

import (
	"context"
	"errors"
	"hash/crc32"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// PGWALHeader deliberately starts only at a long header. A page magic
// inside a running segment must not cause a second, overlapping export.
func PGWALHeader(b []byte) bool {
	if len(b) < 40 {
		return false
	}
	switch le.Uint16(b) {
	case 0xd101, 0xd106, 0xd10d, 0xd110, 0xd113, 0xd116, 0xd118:
	default:
		return false
	}
	flags := le.Uint16(b[2:])
	size := uint64(le.Uint32(b[32:]))
	base := le.Uint64(b[8:])
	rem := le.Uint32(b[16:])
	return flags&2 != 0 && flags & ^uint16(7) == 0 && (flags&1 != 0) == (rem != 0) && rem < 1<<30 &&
		le.Uint32(b[4:]) != 0 && le.Uint64(b[24:]) != 0 && le.Uint32(b[36:]) == pgBlock &&
		size >= 1<<20 && size <= 1<<30 && size&(size-1) == 0 && base != 0 && base%size == 0 && base+size > base
}

var walCRC = crc32.MakeTable(crc32.Castagnoli)

const walMaxRecords = 1 << 20

type walState struct {
	magic                   uint16
	timeline                uint32
	base                    uint64
	size                    int64
	initial, skip, switched bool
	remain                  int
	// Records can span page boundaries, including inside their headers.
	record          [24]byte
	headerN         int
	crc             uint32
	start, previous uint64
	good            int
	prefix          int64
}

func (w *walState) add(p []byte) {
	if w.skip {
		return
	}
	n := copy(w.record[w.headerN:], p)
	w.headerN += n
	w.crc = crc32.Update(w.crc, walCRC, p[n:])
}

func (w *walState) header() string {
	r := w.record[:]
	if w.headerN != 24 || r[16]&12 != 0 || r[18] != 0 || r[19] != 0 {
		return "invalid WAL record header"
	}
	if r[17] > 21 && (r[17] < 128 || w.magic < 0xd110) {
		return "unsupported WAL resource manager"
	}
	prev := le.Uint64(r[8:])
	if prev%8 != 0 || prev >= w.start || w.good > 0 && prev != w.previous || w.good == 0 && prev >= w.base {
		return "inconsistent WAL previous record position"
	}
	if r[17] == 0 && r[16]&0xf0 == 0x40 && le.Uint32(r) != 24 {
		return "invalid WAL switch record length"
	}
	return ""
}

func (w *walState) finish() string {
	if w.skip {
		w.skip = false
		return ""
	}
	if why := w.header(); why != "" {
		return why
	}
	r := w.record[:]
	if crc32.Update(w.crc, walCRC, r[:20]) != le.Uint32(r[20:]) {
		return "WAL record CRC32C mismatch"
	}
	if r[17] == 0 && r[16]&0xf0 == 0x40 {
		w.switched = true
	}
	w.previous = w.start
	w.good++
	return ""
}

func (w *walState) page(p []byte, pos int64) string {
	if w.switched {
		if !allZero(p) {
			return "nonzero bytes after WAL switch"
		}
		return ""
	}
	long := pos == 0
	at := 24
	if long {
		at = 40
	}
	if len(p) < at {
		return "missing WAL page header"
	}
	flags := le.Uint16(p[2:])
	if le.Uint16(p) != w.magic || flags & ^uint16(7) != 0 || (flags&2 != 0) != long ||
		le.Uint32(p[4:]) != w.timeline || le.Uint64(p[8:]) != w.base+uint64(pos) ||
		(flags&1 != 0) != (w.remain != 0) || int(le.Uint32(p[16:])) != w.remain {
		return "inconsistent WAL page position, timeline or continuation"
	}
	for at < len(p) {
		if w.switched {
			if !allZero(p[at:]) {
				return "nonzero padding after WAL switch"
			}
			return ""
		}
		if w.remain == 0 {
			if w.good == walMaxRecords {
				return "WAL record count limit reached"
			}
			if len(p)-at < 4 {
				return "short WAL record length"
			}
			n := le.Uint32(p[at:])
			if n < 24 || n >= 1<<30 {
				return "invalid or missing WAL record length"
			}
			w.remain = int(n)
			w.start = w.base + uint64(pos) + uint64(at)
			w.crc, w.headerN = 0, 0
		}
		chunk := min(w.remain, len(p)-at)
		w.add(p[at : at+chunk])
		w.remain -= chunk
		at += chunk
		if w.remain != 0 {
			break
		}
		if why := w.finish(); why != "" {
			return why
		}
		if w.good > 0 {
			w.prefix = pos + int64(at)
		}
		aligned := (at + 7) &^ 7
		if aligned > len(p) || !allZero(p[at:aligned]) {
			return "short or nonzero WAL record padding"
		}
		at = aligned
		if w.good > 0 {
			w.prefix = pos + int64(at)
		}
	}
	return ""
}

// Gather at most one page up to the first gap, never the bytes after it.
func (s scope) walRead(pos, n int64) ([]byte, error) {
	span := c.Span{Offset: s.off + pos, Length: n}
	b := make([]byte, 0, n)
	err := s.v.Read(s.ctx, span, func(p content.Piece) error {
		if len(p.Bytes) == 0 {
			return content.ErrGap
		}
		if p.Offset != span.Offset+int64(len(b)) || int64(len(p.Bytes)) != p.Length || !span.Contains(p.Span) {
			return c.ErrCorrupt
		}
		b = append(b, p.Bytes...)
		return nil
	})
	if errors.Is(err, content.ErrGap) {
		err = nil
	}
	return b, err
}

func PGWAL(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "pgwal")
	if e != nil {
		return nil, e
	}
	h, ok, e := s.read(0, 40)
	if e != nil || !ok || !PGWALHeader(h) {
		return nil, e
	}
	w := walState{magic: le.Uint16(h), timeline: le.Uint32(h[4:]), base: le.Uint64(h[8:]),
		size: int64(le.Uint32(h[32:])), remain: int(le.Uint32(h[16:]))}
	w.initial = w.remain > 0
	w.skip = w.initial
	stop := func(why string) ([]validate.Match, error) {
		if w.good == 0 {
			return s.result(40, "unbounded", why)
		}
		if w.initial {
			why += "; leading continuation cannot be verified here"
		}
		return s.result(w.prefix, "prefix", why+"; only through last complete WAL record")
	}
	for pos := int64(0); pos < w.size; pos += pgBlock {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if pos >= s.limit {
			return stop("WAL segment exceeds authorized limit")
		}
		b, e := s.walRead(pos, min(int64(pgBlock), s.limit-pos))
		if e != nil {
			return nil, e
		}
		if why := w.page(b, pos); why != "" {
			return stop(why)
		}
		if len(b) != pgBlock {
			return stop("missing bytes in WAL segment")
		}
	}
	if w.good == 0 {
		return stop("no complete WAL records in this segment")
	}
	if w.remain != 0 && w.headerN == 24 {
		if why := w.header(); why != "" {
			return stop(why)
		}
	}
	if w.initial || w.remain != 0 {
		return s.result(w.size, "structured", "WAL segment with boundary continuation; internal records pass CRC32C, crossing records unverified")
	}
	return s.result(w.size, "passed", "WAL segment with complete record CRC32C checks; page headers checked by structure only")
}
