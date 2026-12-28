package binary

import (
	"context"
	"errors"
	"fmt"
	"hash/adler32"
	"hash/crc32"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// https://fileformats.org/data/compression/lzo/
const LzopMagic = "\x89LZO\x00\r\n\x1a\n"

const (
	lzoAdlerPlain  = 1
	lzoAdlerStored = 2
	lzoExtra       = 0x40
	lzoCRCPlain    = 0x100
	lzoCRCStored   = 0x200
	lzoMulti       = 0x400
	lzoFilter      = 0x800
	lzoCRCHeader   = 0x1000
)

var (
	errLzoBlock   = errors.New("invalid lzop data block")
	errLzoHeader  = errors.New("invalid lzop header")
	errLzoVersion = errors.New("unsupported lzop version, method or feature")
	errLzoCheck   = errors.New("invalid lzop checksum")
	errLzoMissing = errors.New("incomplete lzop frame or record limit")
	errLzoLimit   = errors.New("lzop block, metadata or expansion limit")
)

type lzopInfo struct {
	flags     uint32
	filter    int
	headerEnd int64
}

func lzopDescriptor(s scope) (lzopInfo, error) {
	const start = int64(len(LzopMagic))
	read := func(at, n int64) ([]byte, error) {
		p, ok, e := s.read(at, n)
		if e != nil {
			return nil, e
		}
		if !ok {
			return nil, errLzoMissing
		}
		return p, nil
	}
	var info lzopInfo
	p, e := read(start, 9)
	if e != nil {
		return info, e
	}
	version := be.Uint16(p)
	if version < 0x0900 {
		return info, errLzoHeader
	}
	flagAt, n := 5, 18
	method := p[4]
	if version >= 0x0940 {
		flagAt, n = 8, 25
		needed := be.Uint16(p[4:])
		if needed < 0x0900 {
			return info, errLzoHeader
		}
		if needed > 0x1040 || p[7] > 9 {
			return info, errLzoVersion
		}
		method = p[6]
	}
	if method < 1 || method > 3 {
		return info, errLzoVersion
	}
	if flagAt == 8 {
		p, e = read(start, 12)
		if e != nil {
			return info, e
		}
	}
	flags := be.Uint32(p[flagAt:])
	info.flags = flags
	if flags&0x000fc000 != 0 || flags&lzoMulti != 0 {
		return info, errLzoVersion
	}
	if flags&lzoAdlerStored != 0 && flags&lzoAdlerPlain == 0 || flags&lzoCRCStored != 0 && flags&lzoCRCPlain == 0 {
		return info, errLzoHeader
	}
	if flags&lzoFilter != 0 {
		n += 4
	}
	p, e = read(start, int64(n))
	if e != nil {
		return info, e
	}
	if flags&lzoFilter != 0 {
		delta := be.Uint32(p[flagAt+4:])
		if delta > 16 {
			return info, errLzoVersion
		}
		info.filter = int(delta)
	}
	check := adler32.Checksum
	if flags&lzoCRCHeader != 0 {
		check = crc32.ChecksumIEEE
	}
	n += int(p[n-1])
	p, e = read(start, int64(n)+4)
	if e != nil {
		return info, e
	}
	if check(p[:n]) != be.Uint32(p[n:]) {
		return info, errLzoCheck
	}
	end := start + int64(n) + 4
	if flags&lzoExtra != 0 {
		p, e = read(end, 4)
		if e != nil {
			return info, e
		}
		size := int64(be.Uint32(p))
		if size > 1<<20 {
			return info, errLzoLimit
		}
		p, e = read(end, size+8)
		if e != nil {
			return info, e
		}
		if check(p[:size+4]) != be.Uint32(p[size+4:]) {
			return info, errLzoCheck
		}
		end += size + 8
	}
	info.headerEnd = end
	return info, nil
}

func (h lzopInfo) blocks(ctx context.Context, r *content.Stream, end, expanded int64) (int, int, error) {
	word := func() (uint32, error) {
		var b [4]byte
		_, e := io.ReadFull(r, b[:])
		return be.Uint32(b[:]), e
	}
	var buf []byte
	compressed := 0
	for count := 0; ; count++ {
		if e := ctx.Err(); e != nil {
			return 0, 0, e
		}
		size, e := word()
		if e != nil {
			return 0, 0, e
		}
		if size == 0 {
			return count, compressed, nil
		}
		if size > 64<<20 || int64(size) > expanded || count >= 1<<20 {
			return 0, 0, errLzoLimit
		}
		stored, e := word()
		if e != nil {
			return 0, 0, e
		}
		if stored == 0 || stored > size {
			return 0, 0, errLzoBlock
		}
		flags := h.flags
		if stored == size {
			flags &^= lzoAdlerStored | lzoCRCStored
		}
		var checks [4]uint32
		for i, mask := range [...]uint32{lzoAdlerPlain, lzoCRCPlain, lzoAdlerStored, lzoCRCStored} {
			if flags&mask != 0 {
				checks[i], e = word()
				if e != nil {
					return 0, 0, e
				}
			}
		}
		if int64(stored) > end-r.Position() {
			return 0, 0, errLzoMissing
		}
		if cap(buf) < int(stored) {
			buf = make([]byte, int(stored))
		}
		data := buf[:stored]
		if _, e = io.ReadFull(r, data); e != nil {
			return 0, 0, e
		}
		if stored < size {
			if flags&lzoAdlerStored != 0 && adler32.Checksum(data) != checks[2] || flags&lzoCRCStored != 0 && crc32.ChecksumIEEE(data) != checks[3] {
				return 0, 0, errLzoCheck
			}
			data, e = content.LZO1XBlock(ctx, data, int64(size))
			if errors.Is(e, c.ErrCorrupt) {
				return 0, 0, errLzoBlock
			}
			if e != nil {
				return 0, 0, e
			}
			compressed++
		}
		if h.filter > 0 {
			for i := h.filter; i < len(data); i++ {
				if i&65535 == 0 {
					if e := ctx.Err(); e != nil {
						return 0, 0, e
					}
				}
				data[i] += data[i-h.filter]
			}
		}
		if flags&lzoAdlerPlain != 0 && adler32.Checksum(data) != checks[0] || flags&lzoCRCPlain != 0 && crc32.ChecksumIEEE(data) != checks[1] {
			return 0, 0, errLzoCheck
		}
		expanded -= int64(size)
	}
}

func Lzop(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "lzop")
	if e != nil {
		return nil, e
	}
	if q.MaxExpanded < 1 {
		return nil, c.ErrRange
	}
	const start = int64(len(LzopMagic))
	magic, ok, e := s.read(0, start)
	if e != nil || !ok || string(magic) != LzopMagic {
		return nil, e
	}
	h, e := lzopDescriptor(s)
	seen := start
	if e == nil {
		seen = h.headerEnd
		if s.limit-seen < 4 {
			return s.short(seen)
		}
		r, err := content.NewStream(ctx, v, c.Span{Offset: off + seen, Length: s.limit - seen})
		if err != nil {
			return nil, err
		}
		var count, compressed int
		count, compressed, e = h.blocks(ctx, r, s.off+s.limit, q.MaxExpanded)
		seen = r.Position() - off
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e == nil {
			check := "no decoded data checksums"
			if h.flags&(lzoAdlerPlain|lzoCRCPlain) != 0 && count > 0 {
				check = "all decoded data blocks checksummed"
			}
			return s.result(seen, "structured", fmt.Sprintf("%d lzop blocks, %d compressed, %s; no whole-stream checksum", count, compressed, check))
		}
	}
	switch {
	case errors.Is(e, content.ErrGap), errors.Is(e, io.EOF), errors.Is(e, io.ErrUnexpectedEOF), errors.Is(e, errLzoMissing):
		return s.result(seen, "unbounded", "incomplete lzop block, descriptor or end marker")
	case errors.Is(e, errLzoLimit), errors.Is(e, errLzoVersion):
		return s.result(seen, "unbounded", e.Error())
	case errors.Is(e, errLzoCheck), errors.Is(e, errLzoHeader):
		return s.result(seen, "failed", e.Error())
	case errors.Is(e, errLzoBlock):
		return s.result(seen, "failed", "invalid LZO1X compressed block or length")
	}
	return nil, e
}
