// Package biff corroborates a narrow, unencrypted BIFF8 workbook profile.
// It neither renders cell values nor evaluates formulas, links or macros.
package biff

import (
	"context"
	"encoding/binary"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/zorrozou/dre/internal/validate/cells"
)

const (
	MaxStream  = 64 << 20
	maxRecords = 1 << 21
	maxSheets  = 4096
	maxStrings = 1 << 20
	bof        = 0x0809
	eof        = 0x000a
	filePass   = 0x002f
	codePage   = 0x0042
	boundSheet = 0x0085
	xf         = 0x00e0
	sst        = 0x00fc
	more       = 0x003c
	wsBool     = 0x0081
	dimensions = 0x0200
)

var le = binary.LittleEndian

// Stats describes checked structure, not the values of recovered cells.
type Stats struct {
	Sheets, Records, Cells, Strings int
}

type decoder struct {
	query       *cells.Search
	tabs        map[int64]cells.Sheet
	current     cells.Sheet
	ctx         context.Context
	src         io.Reader
	size, pos   int64
	err         error
	head        [4]byte
	buf         [8224]byte
	sheets      map[int64]bool
	names       map[string]bool
	visible     bool
	formats     int
	refs, total uint32
	stats       Stats
}

func (d *decoder) read(b []byte) bool {
	if d.err != nil || int64(len(b)) > d.size-d.pos {
		return false
	}
	if d.err = d.ctx.Err(); d.err != nil {
		return false
	}
	if _, d.err = io.ReadFull(d.src, b); d.err != nil {
		return false
	}
	d.pos += int64(len(b))
	return true
}

// The returned body aliases a single record buffer until the next read.
func (d *decoder) record() (uint16, []byte, bool) {
	if d.stats.Records >= maxRecords || !d.read(d.head[:]) {
		return 0, nil, false
	}
	tag, n := le.Uint16(d.head[:]), int(le.Uint16(d.head[2:]))
	if tag == 0 || tag == 0xffff || tag == filePass || n > len(d.buf) || !d.read(d.buf[:n]) {
		return 0, nil, false
	}
	d.stats.Records++
	return tag, d.buf[:n], true
}

func (d *decoder) start(kind uint16) bool {
	tag, b, ok := d.record()
	return ok && tag == bof && len(b) == 16 && le.Uint16(b) == 0x0600 && le.Uint16(b[2:]) == kind
}

func (d *decoder) addSheet(b []byte) bool {
	if len(b) < 9 || len(d.sheets) >= maxSheets || b[4]&3 == 3 || b[5] != 0 {
		return false
	}
	at := int64(le.Uint32(b))
	if at < d.pos || at >= d.size || d.sheets[at] {
		return false
	}
	count := int(b[6])
	wide := int(b[7])
	if wide > 1 || count < 1 || count > 31 || len(b) != 8+count*(wide+1) {
		return false
	}
	var units [31]uint16
	for i := 0; i < count; i++ {
		if wide == 1 {
			units[i] = le.Uint16(b[8+i*2:])
		} else {
			units[i] = uint16(b[8+i])
		}
	}
	if units[0] == '\'' || units[count-1] == '\'' {
		return false
	}
	for i := 0; i < count; i++ {
		u := units[i]
		switch u {
		case 0, 3, ':', '\\', '*', '?', '/', '[', ']':
			return false
		}
		if utf16.IsSurrogate(rune(u)) {
			if u >= 0xdc00 || i+1 >= count || units[i+1] < 0xdc00 || units[i+1] >= 0xe000 {
				return false
			}
			i++
		}
	}
	name := strings.ToUpper(string(utf16.Decode(units[:count])))
	if d.names[name] {
		return false
	}
	d.names[name] = true
	if d.query != nil {
		d.tabs[at] = d.query.Tab(b[4]&3 != 0)
	}
	d.sheets[at] = true
	d.visible = d.visible || b[4]&3 == 0
	return true
}

func (d *decoder) globals() bool {
	if !d.start(5) {
		return false
	}
	seenCodePage, seenSST := false, false
	for {
		tag, b, ok := d.record()
		if !ok {
			return false
		}
		switch tag {
		case bof, wsBool, dimensions, blank, mulBlank, number, rk, mulRK, boolean, labelSST, formula:
			return false
		case eof:
			return len(b) == 0 && seenCodePage && d.visible && d.formats >= 16
		case codePage:
			if seenCodePage || len(b) != 2 || le.Uint16(b) != 1200 {
				return false
			}
			seenCodePage = true
		case xf:
			if !seenCodePage || len(d.sheets) != 0 || len(b) != 20 || d.formats >= 4096 {
				return false
			}
			d.formats++
		case boundSheet:
			if d.formats < 16 || seenSST || !d.addSheet(b) {
				return false
			}
		case sst:
			if seenSST || len(d.sheets) == 0 || !d.strings(b) {
				return false
			}
			seenSST = true
		case more:
			// Only SST continuation records are supported by this profile.
			return false
		}
	}
}

func (d *decoder) workbook() bool {
	if !d.globals() {
		return false
	}
	d.stats.Sheets = len(d.sheets)
	for len(d.sheets) > 0 {
		if !d.sheets[d.pos] {
			return false
		}
		if d.query != nil {
			d.current = d.tabs[d.pos]
			if d.current.Number == 0 {
				return false
			}
		}
		delete(d.sheets, d.pos)
		if !d.sheet() {
			return false
		}
	}
	// Some writers pad the Workbook stream to a 4 KiB boundary.
	left := d.size - d.pos
	if d.stats.Cells == 0 || d.refs != d.total || left > 4096 || !d.read(d.buf[:left]) {
		return false
	}
	for _, x := range d.buf[:left] {
		if x != 0 {
			return false
		}
	}
	return true
}

// Check consumes no more than size bytes. A false result with a nil error
// leaves only the separately checked compound document as evidence.
func Check(ctx context.Context, r io.Reader, size int64) (Stats, bool, error) {
	return Inspect(ctx, r, size, nil)
}

// Inspect optionally records literal positions. Callers may use them
// only if the decoder and the enclosing compound document both succeed.
func Inspect(ctx context.Context, r io.Reader, size int64, q *cells.Search) (Stats, bool, error) {
	if err := ctx.Err(); err != nil {
		return Stats{}, false, err
	}
	if r == nil || size < 1 || size > MaxStream {
		return Stats{}, false, nil
	}
	d := decoder{ctx: ctx, src: r, size: size, sheets: make(map[int64]bool), names: make(map[string]bool)}
	if q != nil {
		d.query = q
		d.tabs = make(map[int64]cells.Sheet)
	}
	if !d.workbook() {
		return Stats{}, false, d.err
	}
	if e := ctx.Err(); e != nil {
		return Stats{}, false, e
	}
	return d.stats, true, nil
}
