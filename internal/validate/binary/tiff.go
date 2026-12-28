package binary

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// Both formats store pointers relative to the TIFF header, not the disk.
// The first directory can be anywhere, including after the pixels.
func TIFFHeader(b []byte) bool {
	if len(b) < 8 {
		return false
	}
	switch string(b[:4]) {
	case "II*\x00":
		return le.Uint32(b[4:]) >= 8
	case "MM\x00*":
		return be.Uint32(b[4:]) >= 8
	case "II+\x00":
		return le.Uint16(b[4:]) == 8 && le.Uint16(b[6:]) == 0
	case "MM\x00+":
		return be.Uint16(b[4:]) == 8 && be.Uint16(b[6:]) == 0
	}
	return false
}

var (
	errTIFStructure = errors.New("inconsistent TIFF directories, entries or picture geometry")
	errTIFRange     = errors.New("TIFF references missing metadata or data beyond record limit")
	errTIFUnknown   = errors.New("unsupported TIFF layout, field type or table size")
	errTIFSpace     = errors.New("unexplained bytes between referenced TIFF regions")
)

const (
	tifHeader = iota
	tifDirectory
	tifField
	tifPixels
)

type tifSpan struct {
	begin, end uint64
	kind       int
}
type tifLink struct {
	at        uint64
	auxiliary bool
}
type tifFile struct {
	scope
	order                 binary.ByteOrder
	pointer, count, entry int
	head                  uint64
	seen                  map[uint64]bool
	pending               []tifLink
	spans                 []tifSpan
	fields, values        uint64
}

func (t *tifFile) uint(b []byte) uint64 {
	switch len(b) {
	case 1:
		return uint64(b[0])
	case 2:
		return uint64(t.order.Uint16(b))
	case 4:
		return uint64(t.order.Uint32(b))
	case 8:
		return t.order.Uint64(b)
	default:
		return 0
	}
}
func (t *tifFile) region(at, size uint64, kind int) error {
	if at < t.head || size == 0 {
		return errTIFStructure
	}
	if at > uint64(t.limit) || size > uint64(t.limit)-at {
		return errTIFRange
	}
	if len(t.spans) >= 1<<19 {
		return errTIFUnknown
	}
	t.spans = append(t.spans, tifSpan{at, at + size, kind})
	return nil
}
func (t *tifFile) bytes(at, n uint64) ([]byte, error) {
	if at > uint64(t.limit) || n > uint64(t.limit)-at {
		return nil, errTIFRange
	}
	b, ok, e := t.read(int64(at), int64(n))
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, errTIFRange
	}
	return b, nil
}

func (t *tifFile) queue(at uint64, aux bool) error {
	if at < t.head || at%2 != 0 || t.seen[at] {
		return errTIFStructure
	}
	if len(t.seen) >= 4096 {
		return errTIFUnknown
	}
	t.seen[at] = true
	t.pending = append(t.pending, tifLink{at, aux})
	return nil
}

// Every pointed-to span participates in the final bounds check, even for
// private fields. Keep only the integers needed for further traversal.
type tifTags map[uint16][]uint64

var tifSize = [...]uint64{0, 1, 1, 2, 4, 8, 1, 1, 2, 4, 8, 4, 8, 4, 0, 0, 8, 8, 8}

func (t *tifFile) field(b []byte, tags tifTags) error {
	tag, typ := t.order.Uint16(b), t.order.Uint16(b[2:])
	if int(typ) >= len(tifSize) || tifSize[typ] == 0 || typ >= 16 && t.pointer != 8 {
		return errTIFUnknown
	}
	width := tifSize[typ]
	count := t.uint(b[4 : 4+t.pointer])
	if count == 0 {
		return errTIFStructure
	}
	if count > uint64(t.limit)/width {
		return errTIFRange
	}
	n := width * count
	value := b[4+t.pointer:]
	var at uint64
	if n > uint64(t.pointer) {
		at = t.uint(value)
		if e := t.region(at, n, tifField); e != nil {
			return e
		}
	}
	link := typ == 13 || typ == 18
	aux := true
	switch tag {
	case 330:
		link, aux = true, false // SubIFDs
	case 34665, 34853, 40965: // EXIF, GPS, interoperability
		if count != 1 {
			return errTIFStructure
		}
		link = true
	case 519, 520, 521: // JPEG table offsets with implicit lengths
		return errTIFUnknown
	case 256, 257, 259, 262, 277, 278, 284, 322, 323, 513, 514:
		if count != 1 || link {
			return errTIFStructure
		}
	case 258, 273, 279, 324, 325:
		if link {
			return errTIFStructure
		}
	default:
		if !link {
			return nil
		}
	}
	if link {
		if typ != 4 && typ != 13 && typ != 16 && typ != 18 {
			return errTIFStructure
		}
		if count > 4096 {
			return errTIFUnknown
		}
	} else if typ != 3 && typ != 4 && typ != 16 {
		return errTIFStructure
	}
	if count > 1<<18 || count > 1<<20-t.values {
		return errTIFUnknown
	}
	t.values += count
	if at != 0 {
		data, e := t.bytes(at, n)
		if e != nil {
			return e
		}
		value = data
	}
	var nums []uint64
	if !link {
		nums = make([]uint64, int(count))
	}
	for i := uint64(0); i < count; i++ {
		v := t.uint(value[:width])
		value = value[width:]
		if link {
			if e := t.queue(v, aux); e != nil {
				return e
			}
		} else {
			nums[i] = v
		}
	}
	if !link {
		tags[tag] = nums
	}
	return nil
}

func (t *tifFile) directory(link tifLink) error {
	b, e := t.bytes(link.at, uint64(t.count))
	if e != nil {
		return e
	}
	count := t.uint(b)
	if count == 0 {
		return errTIFStructure
	}
	if count > 4096 || t.fields+count > 65536 {
		return errTIFUnknown
	}
	t.fields += count
	size := count*uint64(t.entry) + uint64(t.pointer)
	if e = t.region(link.at, uint64(t.count)+size, tifDirectory); e != nil {
		return e
	}
	b, e = t.bytes(link.at+uint64(t.count), size)
	if e != nil {
		return e
	}
	tags := tifTags{}
	seen := make(map[uint16]bool)
	for i := uint64(0); i < count; i++ {
		id := t.order.Uint16(b)
		if seen[id] {
			return errTIFStructure
		}
		seen[id] = true
		if e = t.field(b[:t.entry], tags); e != nil {
			return e
		}
		b = b[t.entry:]
	}
	if next := t.uint(b); next != 0 {
		if e = t.queue(next, link.auxiliary); e != nil {
			return e
		}
	}
	return t.image(tags, link.auxiliary)
}

func (tags tifTags) get(key uint16, fallback uint64) uint64 {
	if len(tags[key]) == 0 {
		return fallback
	}
	return tags[key][0]
}

// TIFF 6.0 sections 8, 15. Tiled images include padding in edge
// tiles. Strips in the bottom row stop at ImageLength instead.
func (t *tifFile) image(z tifTags, aux bool) error {
	strips := z[273] != nil || z[279] != nil
	tiles := z[324] != nil || z[325] != nil
	if z[513] != nil || z[514] != nil {
		start, n := z.get(513, 0), z.get(514, 0)
		if n < 4 {
			return errTIFStructure
		}
		if e := t.region(start, n, tifPixels); e != nil {
			return e
		}
		// A thumbnail has its own marker grammar. SOI and EOI alone
		// cannot establish that the intervening bytes form one record.
		begin := t.off + int64(start)
		image, e := JPEG(t.ctx, t.v, begin, nil, c.Request{MaxRecord: int64(n)})
		if e != nil {
			return e
		}
		if len(image) != 1 || image[0].Result != "structured" || image[0].End != begin+int64(n) {
			return errTIFUnknown
		}
		if !strips && !tiles {
			return nil
		}
	}
	if aux && !strips && !tiles {
		return nil
	}
	if strips == tiles {
		return errTIFStructure
	}
	w, h := z.get(256, 0), z.get(257, 0)
	planes, samples, packing := uint64(1), z.get(277, 1), z.get(284, 1)
	if w == 0 || h == 0 || packing < 1 || packing > 2 || samples == 0 || z.get(259, 1) == 0 {
		return errTIFStructure
	}
	if w > 0xffffffff || h > 0xffffffff || samples > 256 {
		return errTIFUnknown
	}
	if packing == 2 {
		planes = samples
	}
	bits := z[258]
	if bits == nil {
		bits = []uint64{1}
	}
	if uint64(len(bits)) != samples {
		return errTIFStructure
	}
	var sum uint64
	for _, b := range bits {
		if b == 0 || b > 128 {
			return errTIFUnknown
		}
		sum += b
	}
	offsets, counts := z[273], z[279]
	width, rows := w, z.get(278, 0xffffffff)
	if tiles {
		offsets, counts = z[324], z[325]
		width, rows = z.get(322, 0), z.get(323, 0)
	} else if z[322] != nil || z[323] != nil {
		return errTIFStructure
	}
	if width < 1 || rows < 1 || width > 0xffffffff || rows > 0xffffffff {
		return errTIFStructure
	}
	n := uint64(len(offsets))
	across, down := (w-1)/width+1, (h-1)/rows+1
	// A factor cannot exceed the bounded array length. This also bounds
	// the intermediate products even for a 64-bit directory.
	if n == 0 || n != uint64(len(counts)) || across > n || down > n || n != across*down*planes {
		return errTIFStructure
	}
	for i, at := range offsets {
		size := counts[i]
		if e := t.region(at, size, tifPixels); e != nil {
			return e
		}
		if z.get(259, 1) != 1 {
			continue
		}
		// Subsampled YCbCr does not use ordinary scanline packing.
		if z.get(262, 0) == 6 {
			return errTIFUnknown
		}
		depth := sum
		if packing == 2 {
			depth = bits[uint64(i)/(across*down)]
		}
		stride := (depth*width + 7) / 8
		want := rows
		if !tiles {
			want = min(rows, h-uint64(i)%down*rows)
		}
		if size%stride != 0 || size/stride != want {
			return errTIFStructure
		}
	}
	return nil
}

func (t *tifFile) boundary() (uint64, error) {
	for len(t.pending) > 0 {
		if e := t.ctx.Err(); e != nil {
			return 0, e
		}
		i := len(t.pending) - 1
		link := t.pending[i]
		t.pending = t.pending[:i]
		if e := t.directory(link); e != nil {
			return 0, e
		}
	}
	slices.SortFunc(t.spans, func(a, b tifSpan) int {
		if a.begin < b.begin {
			return -1
		}
		if a.begin > b.begin {
			return 1
		}
		return 0
	})
	last := tifSpan{0, t.head, tifHeader}
	var padding uint64
	for _, x := range t.spans {
		if x.begin < last.end {
			if x == last && (x.kind == tifField || x.kind == tifPixels) {
				continue
			}
			return 0, errTIFStructure
		}
		if n := x.begin - last.end; n != 0 {
			// No global file length exists. Do not bridge unrelated disk data
			// or append alignment bytes after the last referenced interval.
			if n > 4095 || padding+n > 1<<20 {
				return 0, errTIFSpace
			}
			b, e := t.bytes(last.end, n)
			if e != nil {
				return 0, e
			}
			for _, v := range b {
				if v != 0 {
					return 0, errTIFSpace
				}
			}
			padding += n
		}
		last = x
	}
	return last.end, nil
}

// TIFF follows a finite graph of directories and pointed-to values.
// https://www.itu.int/itudoc/itu-t/com16/tiff-fx/docs/tiff6.pdf
// https://libtiff.gitlab.io/libtiff/specification/bigtiff.html
func TIFF(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "tiff")
	if e != nil {
		return nil, e
	}
	b, ok, e := s.read(0, 8)
	if e != nil || !ok || !TIFFHeader(b) {
		return nil, e
	}
	t := tifFile{scope: s, order: le, pointer: 4, count: 2, entry: 12, head: 8, seen: make(map[uint64]bool)}
	if b[0] == 'M' {
		t.order = be
	}
	first := t.uint(b[4:])
	if t.order.Uint16(b[2:]) == 43 {
		t.pointer, t.count, t.entry, t.head = 8, 8, 20, 16
		b, ok, e = s.read(8, 8)
		if e != nil {
			return nil, e
		}
		if !ok {
			return s.short(8)
		}
		first = t.uint(b)
	}
	var end uint64
	if e = t.queue(first, false); e == nil {
		end, e = t.boundary()
	}
	switch e {
	case nil:
		return s.result(int64(end), "structured", "TIFF directory graph, image regions and referenced values establish the last byte, pixel data not decoded or authenticated")
	case errTIFStructure:
		return s.result(8, "failed", e.Error())
	case errTIFUnknown, errTIFRange, errTIFSpace:
		return s.result(8, "unbounded", e.Error())
	default:
		return nil, e
	}
}
