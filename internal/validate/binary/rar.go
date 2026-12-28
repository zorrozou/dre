package binary

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"unicode/utf8"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const rarPrefix = "Rar!\x1a\x07"
const RAR4Magic = rarPrefix + "\x00"
const RAR5Marker = rarPrefix + "\x01"

type rarBlock struct {
	size, packed int64
	crc          uint32
	end, check   bool
}

type rarFault string

const (
	rarOK      rarFault = ""
	rarUnknown rarFault = "unsupported RAR block or volume layout"
	rarDamage  rarFault = "inconsistent RAR block header or sizes"
	rarMissing rarFault = "incomplete RAR header or record limit"
	rarBadCRC  rarFault = "RAR header checksum mismatch"
)

// RAR4 uses a 16-bit truncation of CRC32 over the common and specific
// header. Old comment subheaders have different CRC coverage.
func (s scope) rar4(at int64, first bool) (rarBlock, rarFault, error) {
	var r rarBlock
	pre, ok, e := s.read(at, 7)
	if e != nil || !ok {
		return r, rarMissing, e
	}
	kind, flags := pre[2], le.Uint16(pre[3:])
	r.size = int64(le.Uint16(pre[5:]))
	if r.size < 7 || first != (kind == 0x73) {
		return r, rarDamage, nil
	}
	if kind == 0x73 && flags&0x183 != 0 || (kind == 0x74 || kind == 0x7a) && flags&0xf != 0 {
		return r, rarUnknown, nil
	}
	h, ok, e := s.read(at, r.size)
	if e != nil || !ok {
		return r, rarMissing, e
	}
	if uint16(crc32.ChecksumIEEE(h[2:])) != le.Uint16(h) {
		return r, rarBadCRC, nil
	}
	switch kind {
	case 0x73:
		want := int64(13)
		if flags&0x200 != 0 {
			want++
		}
		if r.size != want || flags&0x8000 != 0 {
			return r, rarDamage, nil
		}
	case 0x74, 0x7a:
		if r.size < 32 || flags&0x8000 == 0 || h[25] < 0x30 || h[25] > 0x35 {
			return r, rarDamage, nil
		}
		name := int(le.Uint16(h[26:]))
		start := 32
		packed, unpacked := uint64(le.Uint32(h[7:])), uint64(le.Uint32(h[11:]))
		if flags&0x100 != 0 {
			if len(h) < 40 {
				return r, rarDamage, nil
			}
			start = 40
			packed |= uint64(le.Uint32(h[32:])) << 32
			unpacked |= uint64(le.Uint32(h[36:])) << 32
		}
		if name == 0 || name > len(h)-start || packed > uint64(s.limit-at-r.size) {
			return r, rarMissing, nil
		}
		if flags&0x400 != 0 {
			return r, rarUnknown, nil
		}
		if flags&0x1000 == 0 && kind == 0x74 && name != len(h)-start {
			return r, rarDamage, nil
		}
		directory := flags&0xe0 == 0xe0
		if directory && (packed != 0 || unpacked != 0) || h[25] == 0x30 && packed != unpacked {
			return r, rarDamage, nil
		}
		r.packed = int64(packed)
		r.crc = le.Uint32(h[16:])
		r.check = h[25] == 0x30 && !directory
	case 0x7b:
		if flags&1 != 0 || flags & ^uint16(0x400f) != 0 {
			return r, rarUnknown, nil
		}
		want := int64(7)
		if flags&2 != 0 {
			want += 4
		}
		if flags&4 != 0 {
			want += 7
		}
		if flags&8 != 0 {
			want += 2
		}
		if r.size != want {
			return r, rarDamage, nil
		}
		r.end = true
	default:
		return r, rarUnknown, nil
	}
	return r, rarOK, nil
}

// RAR5 allows a vint to occupy more bytes than its minimal form.
// A malformed field poisons the rest of the record.
type rarFields struct {
	b   []byte
	bad bool
}

func (f *rarFields) number() uint64 {
	n, k := binary.Uvarint(f.b)
	if k <= 0 || f.bad {
		f.bad = true
		return 0
	}
	f.b = f.b[k:]
	return n
}
func (f *rarFields) take(n uint64) []byte {
	if f.bad || n > uint64(len(f.b)) {
		f.bad = true
		return nil
	}
	p := f.b[:n]
	f.b = f.b[n:]
	return p
}
func (f *rarFields) done() bool { return !f.bad && len(f.b) == 0 }

func rarExtras(b []byte, kind uint64) rarFault {
	f := rarFields{b: b}
	for len(f.b) > 0 {
		size := f.number()
		record := rarFields{b: f.take(size)}
		if f.bad || size == 0 {
			return rarDamage
		}
		field := record.number()
		if record.bad || field == 0 {
			return rarDamage
		}
		if (kind == 2 || kind == 3) && field == 1 {
			return rarUnknown
		}
	}
	return rarOK
}

// https://www.rarlab.com/technote.htm
func (s scope) rar5(at int64, first bool) (rarBlock, rarFault, error) {
	var r rarBlock
	pre, ok, e := s.read(at, 7)
	if e != nil || !ok {
		return r, rarMissing, e
	}
	n, k := binary.Uvarint(pre[4:])
	if k < 1 || n < 3 || n > 0x1fffff {
		return r, rarDamage, nil
	}
	r.size = int64(4+k) + int64(n)
	h, ok, e := s.read(at, r.size)
	if e != nil || !ok {
		return r, rarMissing, e
	}
	if le.Uint32(h) != crc32.ChecksumIEEE(h[4:]) {
		return r, rarBadCRC, nil
	}
	f := rarFields{b: h[4+k:]}
	kind, flags := f.number(), f.number()
	if f.bad {
		return r, rarDamage, nil
	}
	if kind == 4 || flags & ^uint64(0x67) != 0 {
		return r, rarUnknown, nil
	}
	if first != (kind == 1) {
		return r, rarDamage, nil
	}
	var extra, packed uint64
	if flags&1 != 0 {
		extra = f.number()
		if extra == 0 {
			return r, rarDamage, nil
		}
	}
	if flags&2 != 0 {
		packed = f.number()
	}
	if f.bad || extra > uint64(len(f.b)) {
		return r, rarDamage, nil
	}
	if packed > uint64(s.limit-at-r.size) {
		return r, rarMissing, nil
	}
	r.packed = int64(packed)
	split := len(f.b) - int(extra)
	if why := rarExtras(f.b[split:], kind); why != rarOK {
		return r, why, nil
	}
	f.b = f.b[:split]
	specific := f.number()
	switch kind {
	case 1:
		if flags&^uint64(5) != 0 || specific&^uint64(0x1c) != 0 {
			return r, rarUnknown, nil
		}
	case 2, 3:
		if specific & ^uint64(15) != 0 {
			return r, rarUnknown, nil
		}
		raw := f.number()
		f.number() // attributes
		if specific&2 != 0 {
			f.take(4)
		}
		if specific&4 != 0 {
			p := f.take(4)
			if f.bad {
				return r, rarDamage, nil
			}
			r.crc = le.Uint32(p)
		}
		info, host := f.number(), f.number()
		name := f.take(f.number())
		if f.bad || len(name) == 0 || !utf8.Valid(name) || bytes.IndexByte(name, 0) >= 0 {
			return r, rarDamage, nil
		}
		method := (info >> 7) & 7
		if method > 5 || host > 1 {
			return r, rarUnknown, nil
		}
		directory := specific&1 != 0
		if directory && (kind != 2 || packed != 0 || raw != 0) || method == 0 && specific&8 == 0 && raw != packed {
			return r, rarDamage, nil
		}
		r.check = method == 0 && !directory && specific&4 != 0
	case 5:
		if specific != 0 || flags&^uint64(4) != 0 {
			return r, rarUnknown, nil
		}
		r.end = true
	default:
		return r, rarUnknown, nil
	}
	if !f.done() {
		return r, rarDamage, nil
	}
	return r, rarOK, nil
}

func RAR(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "rar4")
	if e != nil {
		return nil, e
	}
	magic, ok, e := s.read(0, 7)
	if e != nil || !ok || string(magic) != RAR4Magic && string(magic) != RAR5Marker {
		return nil, e
	}
	begin := int64(7)
	if magic[6] == 1 {
		b, ok, e := s.read(7, 1)
		if e != nil || !ok || b[0] != 0 {
			return nil, e
		}
		begin = 8
		s.codec = "rar5"
	}
	at := begin
	var headerBytes int64
	for count := 0; count < 1<<17 && headerBytes < 64<<20; count++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var r rarBlock
		var why rarFault
		if begin == 8 {
			r, why, e = s.rar5(at, at == begin)
		} else {
			r, why, e = s.rar4(at, at == begin)
		}
		if e != nil {
			return nil, e
		}
		if why != rarOK {
			status := "unbounded"
			if why == rarDamage || why == rarBadCRC {
				status = "failed"
			}
			return s.result(begin, status, string(why))
		}
		headerBytes += r.size
		at += r.size
		if r.end {
			return s.result(at, "structured", "RAR block sizes and header CRCs agree through the end marker, compressed contents not checked")
		}
		if r.check {
			got, available, e := s.storedCRC(at, r.packed)
			if e != nil {
				return nil, e
			}
			if available && got != r.crc {
				return s.result(begin, "failed", "stored RAR member CRC mismatch")
			}
		}
		at += r.packed
	}
	return s.result(begin, "unbounded", "RAR block count or header limit exceeded")
}
