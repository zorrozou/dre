package binary

import (
	"context"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

func JPEGHeader(h []byte) bool {
	if len(h) < 4 || string(h[:3]) != "\xff\xd8\xff" {
		return false
	}
	return h[3] == 0xff || jpegSegment(h[3])
}

func jpegSegment(mark byte) bool {
	switch mark {
	case 0xc0, 0xc1, 0xc2, 0xc4, 0xda, 0xdb, 0xdd, 0xfe:
		return true
	}
	return mark >= 0xe0 && mark <= 0xef
}

type jpegFrame struct {
	frame    byte
	channels [256]bool
	scanned  [256]bool
	qt       [4]bool
	dc, ac   [4]bool
	qkey     [256]byte
	restart  bool
	count    int
}

func (j *jpegFrame) start(mark byte, b []byte) bool {
	if j.frame != 0 || len(b) < 9 || b[0] != 8 && !(b[0] == 12 && mark != 0xc0) || be.Uint16(b[1:]) == 0 || be.Uint16(b[3:]) == 0 {
		return false
	}
	n := int(b[5])
	if n == 0 || n > 4 || len(b) != 6+3*n {
		return false
	}
	for k := 6; k < len(b); k += 3 {
		id, x, y, q := b[k], b[k+1]>>4, b[k+1]&15, b[k+2]
		if j.channels[id] || x < 1 || x > 4 || y < 1 || y > 4 || q > 3 {
			return false
		}
		j.channels[id] = true
		j.qkey[id] = q
	}
	j.frame = mark
	return true
}

func (j *jpegFrame) tables(mark byte, b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for len(b) != 0 {
		kind, key := b[0]>>4, b[0]&15
		b = b[1:]
		if kind > 1 || key > 3 {
			return false
		}
		if mark == 0xdb {
			size := 64 * (1 + int(kind))
			if len(b) < size {
				return false
			}
			b = b[size:]
			j.qt[key] = true
		} else {
			if len(b) < 16 {
				return false
			}
			n := 0
			for _, k := range b[:16] {
				n += int(k)
			}
			if n < 1 || n > 256 || 16+n > len(b) {
				return false
			}
			b = b[16+n:]
			if kind == 0 {
				j.dc[key] = true
			} else {
				j.ac[key] = true
			}
		}
	}
	return true
}
func (j *jpegFrame) scan(b []byte) bool {
	if j.frame == 0 || len(b) < 6 || b[0] < 1 || b[0] > 4 || len(b) != 4+2*int(b[0]) || j.count >= 1024 {
		return false
	}
	end := len(b) - 3
	ss, se, approx := b[end], b[end+1], b[end+2]
	if j.frame == 0xc2 {
		if ss > se || se > 63 || ss == 0 && se != 0 || ss != 0 && b[0] != 1 || approx>>4 > 13 || approx&15 > 13 {
			return false
		}
	} else if ss != 0 || se != 63 || approx != 0 {
		return false
	}
	var selected [256]bool
	for k := 1; k < end; k += 2 {
		id, dc, ac := b[k], b[k+1]>>4, b[k+1]&15
		if selected[id] || !j.channels[id] || !j.qt[j.qkey[id]] || dc > 3 || ac > 3 {
			return false
		}
		if ss == 0 && approx>>4 == 0 && !j.dc[dc] || se > 0 && !j.ac[ac] {
			return false
		}
		if ss > 0 && !j.scanned[id] || ss == 0 && j.scanned[id] && approx>>4 == 0 {
			return false
		}
		selected[id] = true
		if ss == 0 {
			j.scanned[id] = true
		}
	}
	j.count++
	return true
}

// nextMarker reads through byte stuffing and restart markers only when
// processing entropy-coded data. The cursor excludes every look-ahead byte.
func nextMarker(s *content.Stream, entropy, restart bool) (byte, error) {
	expected := byte(0xd0)
	body := false
	for {
		b, e := s.ReadByte()
		if e != nil {
			return 0, e
		}
		if b != 0xff {
			if !entropy {
				return 0, nil
			}
			body = true
			continue
		}
		for b == 0xff {
			b, e = s.ReadByte()
			if e != nil {
				return 0, e
			}
		}
		if !entropy {
			return b, nil
		}
		if b == 0 {
			body = true
			continue
		}
		if !body {
			return 0, nil
		}
		if b < 0xd0 || b > 0xd7 {
			return b, nil
		}
		if !restart || b != expected {
			return 0, nil
		}
		expected = 0xd0 + ((expected + 1) & 7)
		body = false
	}
}

// JPEG validates baseline, extended sequential or progressive DCT frames.
// An MPF index may identify a complete file in addition to its primary.
// Segment bytes may themselves contain marker-looking data or other files.
// No metadata path is interpreted. No pixels are allocated.
func JPEG(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	w, e := window(ctx, v, off, q, "jpeg")
	if e != nil {
		return nil, e
	}
	var mp pictureIndex
	first, e := singleJPEG(w, &mp)
	if e != nil || !mp.seen || len(first) != 1 || !first[0].Bounded() {
		return first, e
	}
	return w.multiJPEG(first[0], mp)
}

// A declared MP entry must be independently valid all the way to its
// own EOI. This scanner never opens a nested MP index.
func singleJPEG(w scope, mp *pictureIndex) ([]validate.Match, error) {
	ctx, v, off := w.ctx, w.v, w.off
	h, ok, e := w.read(0, 4)
	if e != nil || !ok || !JPEGHeader(h) {
		return nil, e
	}
	s, e := content.NewStream(ctx, v, c.Span{Offset: off, Length: w.limit})
	if e != nil {
		return nil, e
	}
	uncertain := func(err error) ([]validate.Match, error) {
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, content.ErrGap) {
			return nil, err
		}
		return w.result(4, "unbounded", "JPEG marker sequence, frame, scan or ending unavailable or unsupported")
	}
	var scratch [4]byte
	if _, e = io.ReadFull(s, scratch[:2]); e != nil {
		return uncertain(e)
	}
	var j jpegFrame
	entropy := false
	var buf []byte
	for count := 0; count < 65536; count++ {
		mark, e := nextMarker(s, entropy, j.restart)
		if e != nil {
			return uncertain(e)
		}
		entropy = false
		if mark == 0xd9 {
			if j.count == 0 || j.channels != j.scanned {
				return uncertain(nil)
			}
			return w.result(s.Position()-off, "structured", "JPEG frame, tables, scan markers and EOI agree, no coefficient decode")
		}
		if !jpegSegment(mark) {
			return uncertain(nil)
		}
		if _, e = io.ReadFull(s, scratch[:2]); e != nil {
			return uncertain(e)
		}
		size := int(be.Uint16(scratch[:])) - 2
		if size < 0 || int64(size) > w.limit-(s.Position()-off) {
			return uncertain(nil)
		}
		if cap(buf) < size {
			buf = make([]byte, 65533)
		}
		b := buf[:size]
		if _, e = io.ReadFull(s, b); e != nil {
			return uncertain(e)
		}
		switch mark {
		case 0xc0, 0xc1, 0xc2:
			if !j.start(mark, b) {
				return uncertain(nil)
			}
		case 0xdb, 0xc4:
			if !j.tables(mark, b) {
				return uncertain(nil)
			}
		case 0xda:
			if !j.scan(b) {
				return uncertain(nil)
			}
			entropy = true
		case 0xdd:
			if len(b) != 2 {
				return uncertain(nil)
			}
			j.restart = be.Uint16(b) != 0
		case 0xe2:
			if len(b) >= 4 && string(b[:4]) == "MPF\x00" {
				// b is scratch storage. Keep only checked frame lengths.
				if !mp.seen && j.count == 0 {
					mp.frames = pictureSizes(b[4:], s.Position()-off-int64(len(b))+4, w.limit)
				} else {
					mp.frames = nil
				}
				mp.seen = true
			}
		case 0xe0:
			if w.codec == "jpeg" && len(b) >= 5 && string(b[:5]) == "JFIF\x00" {
				w.codec = "jpeg-jfif"
			}
		case 0xe1:
			if len(b) >= 6 && string(b[:6]) == "Exif\x00\x00" {
				w.codec = "jpeg-exif"
			}
		}
	}
	return uncertain(nil)
}
