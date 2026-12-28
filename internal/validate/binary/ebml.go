package binary

// EBML framing for Matroska. See RFC 8794 sections 4-7 and 11,
// with the updated Element ID rules in RFC 9559 section 4.
import (
	"hash/crc32"
	"math/bits"
)

const (
	ebHeader      = 0x1a45dfa3
	ebSegment     = 0x18538067
	ebInfo        = 0x1549a966
	ebTracks      = 0x1654ae6b
	ebCluster     = 0x1f43b675
	ebSeekHead    = 0x114d9b74
	ebCues        = 0x1c53bb6b
	ebAttachments = 0x1941a469
	ebChapters    = 0x1043a770
	ebTags        = 0x1254c367
	ebVoid        = 0xec
	ebCRC         = 0xbf
)

type ebElement struct {
	id               uint32
	start, data, end int64
	open             bool
}

func (el ebElement) size() int64 { return el.end - el.data }

type ebReader struct {
	scope
	maxSizeWidth int
	count        int
	err          error
	reason       string
	unsupported  bool
}

func (r *ebReader) stop(reason string) bool {
	if r.reason == "" {
		r.reason = reason
		r.unsupported = true
	}
	return false
}
func (r *ebReader) reject(reason string) bool {
	if r.reason == "" {
		r.reason = reason
	}
	return false
}

func (r *ebReader) bytes(pos, n int64) []byte {
	if r.err != nil || r.reason != "" {
		return nil
	}
	b, ok, err := r.read(pos, n)
	if err != nil {
		r.err = err
		return nil
	}
	if !ok {
		r.stop("missing EBML input")
		return nil
	}
	return b
}

// Preserve the marker for element IDs only. Sizes may deliberately use
// extra bytes and a maximum value is special only in a size field.
func (r *ebReader) vint(pos *int64, end int64, maxWidth int, id bool) (uint64, int, bool) {
	if *pos >= end {
		return 0, 0, false
	}
	b := r.bytes(*pos, 1)
	if b == nil {
		return 0, 0, false
	}
	w := bits.LeadingZeros8(b[0]) + 1
	if w > maxWidth || int64(w) > end-*pos {
		return 0, 0, false
	}
	v := uint64(b[0] & byte(0xff>>w))
	if w > 1 {
		rest := r.bytes(*pos+1, int64(w-1))
		if rest == nil {
			return 0, 0, false
		}
		for _, c := range rest {
			v = v<<8 | uint64(c)
		}
	}
	if id {
		if v == ebMax(w) || w > 1 && v < ebMax(w-1) {
			return 0, 0, false
		}
		v |= 1 << (7 * w)
	}
	*pos += int64(w)
	return v, w, true
}

func ebMax(width int) uint64 { return 1<<(7*width) - 1 }

// A declared Segment may be longer than the bytes available for
// evaluation. Only whole child elements fit in the clipped read window.
func (r *ebReader) element(pos, end int64, segment bool) (ebElement, bool) {
	var el ebElement
	if r.count >= 1<<20 {
		return el, r.stop("EBML element count limit")
	}
	r.count++
	el.start = pos
	id, _, ok := r.vint(&pos, end, 4, true)
	if !ok {
		return el, r.reject("invalid EBML element ID")
	}
	n, w, ok := r.vint(&pos, end, r.maxSizeWidth, false)
	if !ok {
		return el, r.reject("invalid EBML size")
	}
	el.id = uint32(id)
	el.data = pos
	el.open = n == ebMax(w)
	if el.open {
		if el.id != ebSegment && el.id != ebCluster {
			return el, r.reject("unexpected unknown EBML length")
		}
		el.end = end
	} else if n > uint64(end-pos) {
		if !segment || el.id != ebSegment {
			return el, r.reject("EBML child exceeds parent")
		}
		el.open = true
		el.end = end
	} else {
		el.end = pos + int64(n)
	}
	return el, true
}

func (r *ebReader) number(el ebElement) (uint64, bool) {
	if el.size() < 1 || el.size() > 8 {
		return 0, false
	}
	b := r.bytes(el.data, el.size())
	if b == nil {
		return 0, false
	}
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v, true
}

func (r *ebReader) crc(el ebElement, end int64) bool {
	if el.id != ebCRC {
		return true
	}
	if el.size() != 4 {
		return r.reject("invalid EBML CRC width")
	}
	raw := r.bytes(el.data, 4)
	if raw == nil {
		return false
	}
	sum := uint32(0)
	for pos := el.end; pos < end; {
		n := min(end-pos, int64(64<<10))
		b := r.bytes(pos, n)
		if b == nil {
			return false
		}
		sum = crc32.Update(sum, crc32.IEEETable, b)
		pos += n
	}
	if sum != le.Uint32(raw) {
		return r.reject("EBML parent CRC mismatch")
	}
	return true
}

// Visit only known master elements. The call graph follows a fixed
// depth schema; no data-controlled descent into payloads or attachments.
func (r *ebReader) children(el ebElement, visit func(ebElement) bool) bool {
	for pos := el.data; pos < el.end; {
		child, ok := r.element(pos, el.end, false)
		if !ok {
			return false
		}
		if child.open {
			return r.reject("unexpected open child element")
		}
		switch child.id {
		case ebCRC:
			if pos != el.data || !r.crc(child, el.end) {
				return false
			}
		case ebVoid:
		default:
			if !visit(child) {
				return false
			}
		}
		pos = child.end
	}
	return true
}
