package binary

import (
	"context"
	"math"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// Adobe Flash Video File Format Specification 10.1, Annex E. DataOffset
// is the length of the extended header, never an embedded file length.
func FLVHeader(h []byte) bool {
	return len(h) >= 9 && string(h[:4]) == "FLV\x01" && h[4]&^byte(5) == 0 && be.Uint32(h[5:]) >= 9
}

const (
	flvMaxMetadata = 1 << 20
	flvMaxTags     = 1 << 20
)

// Read only inert AMF0 values. The count on an ECMA array is advisory,
// never an allocation size. Only a top-level filesize is relevant.
type flvAMF struct {
	data     []byte
	nodes    int
	declared int64
	hasSize  bool
}

func (a *flvAMF) take(n int) []byte {
	if n < 0 || n > len(a.data) {
		return nil
	}
	b := a.data[:n]
	a.data = a.data[n:]
	return b
}
func (a *flvAMF) text() []byte {
	n := a.take(2)
	if n == nil {
		return nil
	}
	return a.take(int(be.Uint16(n)))
}
func (a *flvAMF) value(depth int, size bool) bool {
	a.nodes++
	if depth > 16 || a.nodes > 32768 || len(a.data) < 1 {
		return false
	}
	kind := a.take(1)[0]
	if size && (a.hasSize || kind != 0) {
		return false
	}
	switch kind {
	case 0:
		b := a.take(8)
		if b == nil {
			return false
		}
		if size {
			f := math.Float64frombits(be.Uint64(b))
			if math.IsNaN(f) || f < 0 || f >= 1<<53 || math.Trunc(f) != f {
				return false
			}
			a.declared = int64(f)
			a.hasSize = true
		}
		return true
	case 1:
		b := a.take(1)
		return b != nil && b[0] <= 1
	case 2:
		return a.text() != nil
	case 3, 8:
		if kind == 8 && a.take(4) == nil {
			return false
		}
		for {
			key := a.text()
			if key == nil || len(a.data) == 0 {
				return false
			}
			if len(key) == 0 && a.data[0] == 9 {
				a.take(1)
				return true
			}
			if !a.value(depth+1, depth == 0 && string(key) == "filesize") {
				return false
			}
		}
	case 5, 6:
		return true
	case 7:
		return a.take(2) != nil
	case 10:
		b := a.take(4)
		if b == nil {
			return false
		}
		count := be.Uint32(b)
		if count > 32768 {
			return false
		}
		for range count {
			if !a.value(depth+1, false) {
				return false
			}
		}
		return true
	case 11:
		return a.take(10) != nil
	case 12:
		b := a.take(4)
		if b == nil {
			return false
		}
		return a.take(int(be.Uint32(b))) != nil
	}
	return false
}

func flvScript(data []byte) (int64, bool) {
	a := flvAMF{data: data}
	if len(data) < 4 || a.take(1)[0] != 2 {
		return 0, false
	}
	name := a.text()
	if string(name) == "@setDataFrame" {
		if len(a.data) == 0 || a.take(1)[0] != 2 {
			return 0, false
		}
		name = a.text()
	}
	if len(name) == 0 || len(a.data) == 0 {
		return 0, false
	}
	if string(name) == "onMetaData" && a.data[0] != 8 && a.data[0] != 3 {
		return 0, false
	}
	if !a.value(0, false) || len(a.data) != 0 {
		return 0, false
	}
	if string(name) != "onMetaData" {
		return 0, true
	}
	return a.declared, true
}

// A supported media tag must have room for its format-specific prefix.
// Do not interpret or execute the compressed payload.
func flvMedia(kind byte, body []byte, size int64) bool {
	if size < 2 {
		return false
	}
	if kind == 8 {
		switch body[0] >> 4 {
		case 0, 1, 2, 3, 4, 5, 6, 7, 8, 11, 14:
			return true
		case 10:
			return size >= 3 && body[1] <= 1
		}
		return false
	}
	frame, codec := body[0]>>4, body[0]&15
	if frame == 5 {
		return size == 2 && (body[1] == 0 || body[1] == 1)
	}
	if frame == 0 || frame > 4 || codec < 1 || codec > 7 {
		return false
	}
	if codec == 7 {
		return size >= 5 && body[1] <= 2 && (body[1] == 2 || size > 5)
	}
	return true
}

func FLV(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "flv")
	if e != nil {
		return nil, e
	}
	h, ok, e := s.read(0, 9)
	if e != nil || !ok || !FLVHeader(h) {
		return nil, e
	}
	flags := h[4]
	pos := int64(be.Uint32(h[5:]))
	if pos > flvMaxMetadata {
		return s.result(9, "unbounded", "FLV header extension limit")
	}
	first, ok, e := s.read(pos, 4)
	if e != nil {
		return nil, e
	}
	if !ok {
		return s.short(9)
	}
	if be.Uint32(first) != 0 {
		return s.result(9, "failed", "invalid initial FLV previous size")
	}
	pos += 4
	var last, declared int64
	var seen byte
	stop := func(result, why string) ([]validate.Match, error) {
		if last == 0 {
			return s.result(9, result, why)
		}
		return s.result(last, "prefix", why+"; only preceding FLV tags with matching sizes")
	}
	finish := func() ([]validate.Match, error) {
		if last == 0 || seen != flags {
			return stop("failed", "missing declared FLV streams")
		}
		if declared > 0 && declared != last {
			return stop("failed", "FLV metadata disagrees with end of tags")
		}
		if declared != 0 {
			return s.result(last, "structured", "FLV tag sizes, stream types and metadata length agree; no payload checksum")
		}
		return s.result(last, "structured", "FLV tag sizes and stream types agree; last complete tag only, no explicit end or payload checksum")
	}
	for count := 0; ; count++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if pos == s.limit {
			if declared != pos && pos < v.Descriptor().Read.End()-off {
				return stop("unbounded", "FLV boundary coincides with record limit")
			}
			return finish()
		}
		typ, ok, e := s.read(pos, 1)
		if e != nil {
			return nil, e
		}
		if !ok {
			if declared == last && last > 0 {
				return finish()
			}
			return stop("unbounded", "missing FLV tag type")
		}
		kind := typ[0] & 31
		if typ[0]&0xc0 != 0 || kind != 8 && kind != 9 && kind != 18 {
			return finish()
		}
		if typ[0]&0x20 != 0 {
			return stop("unbounded", "unsupported FLV flags or filtered tag")
		}
		if count >= flvMaxTags {
			return stop("unbounded", "FLV tag count limit")
		}
		header, ok, e := s.read(pos+1, 10)
		if e != nil {
			return nil, e
		}
		if !ok {
			return stop("unbounded", "short FLV tag")
		}
		size := int64(header[0])<<16 | int64(be.Uint16(header[1:]))
		if size == 0 || header[7] != 0 || header[8] != 0 || header[9] != 0 || count == 0 && be.Uint32(header[3:]) != 0 {
			return stop("failed", "invalid FLV tag length, initial timestamp or stream ID")
		}
		if size+15 > s.limit-pos {
			return stop("unbounded", "FLV tag exceeds available bytes")
		}
		tail, ok, e := s.read(pos+11+size, 4)
		if e != nil {
			return nil, e
		}
		if !ok {
			return stop("unbounded", "missing FLV previous size")
		}
		if int64(be.Uint32(tail)) != size+11 {
			return stop("failed", "FLV previous size mismatch")
		}
		n := min(size, int64(5))
		if kind == 18 {
			if size > flvMaxMetadata {
				return stop("unbounded", "FLV metadata limit")
			}
			n = size
		}
		body, ok, e := s.read(pos+11, n)
		if e != nil {
			return nil, e
		}
		if !ok {
			return stop("unbounded", "missing FLV tag data")
		}
		if kind == 18 {
			length, valid := flvScript(body)
			if !valid {
				return stop("unbounded", "unsupported or invalid FLV script data")
			}
			if length > 0 {
				if declared != 0 && declared != length {
					return stop("failed", "conflicting FLV sizes")
				}
				declared = length
			}
		} else {
			bit := byte(4)
			if kind == 9 {
				bit = 1
			}
			if flags&bit == 0 || !flvMedia(kind, body, size) {
				return stop("failed", "invalid or undeclared FLV media tag")
			}
			seen |= bit
		}
		pos += 15 + size
		last = pos
	}
}
