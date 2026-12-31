// Package cfb checks a bounded [MS-CFB] compound file without opening
// streams as files or interpreting their contents as executable objects.
package cfb

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const Magic = "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"

const (
	free         = uint32(0xffffffff)
	end          = uint32(0xfffffffe)
	fatSector    = uint32(0xfffffffd)
	difSector    = uint32(0xfffffffc)
	maxSectors   = 1 << 20
	maxDirectory = 1 << 15
	maxDepth     = 128
	miniBytes    = 64
	cutoff       = 4096
)

var (
	bad  = errors.New("inconsistent or unsupported compound file")
	lost = errors.New("unavailable compound metadata")
	over = errors.New("compound metadata limit")
	le   = binary.LittleEndian
)

func u16(b []byte, i int) uint16 { return le.Uint16(b[i:]) }
func u32(b []byte, i int) uint32 { return le.Uint32(b[i:]) }
func zero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

// Header is a prefilter only. Never infer a file length from a count here.
func Header(b []byte) bool {
	if len(b) < 76 || !bytes.Equal(b[:8], []byte(Magic)) || !zero(b[8:24]) ||
		u16(b, 28) != 0xfffe || u16(b, 32) != 6 || !zero(b[34:40]) || u32(b, 56) != cutoff || u32(b, 44) == 0 {
		return false
	}
	switch u16(b, 26) {
	case 3:
		return u16(b, 30) == 9 && u32(b, 40) == 0
	case 4:
		return u16(b, 30) == 12 && u32(b, 40) > 0
	}
	return false
}

type compound struct {
	ctx                     context.Context
	view                    content.View
	base, limit, unit       int64
	max                     uint32
	major                   uint16
	fat, mini               allocation
	directory               []entry
	streamCount, smallCount int
	root                    []uint32
}

func (d *compound) read(at, size int64) ([]byte, error) {
	if err := d.ctx.Err(); err != nil {
		return nil, err
	}
	if at < 0 || size < 1 || at > d.limit-size {
		return nil, bad
	}
	data, ok, e := content.Exact(d.ctx, d.view, d.base+at, size)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, lost
	}
	return data, nil
}

func (d *compound) sector(i uint32) ([]byte, error) {
	if i >= d.max {
		return nil, bad
	}
	return d.read((int64(i)+1)*d.unit, d.unit)
}

// No range-lock sector support. Sampling arbitrary following bytes to
// guess trailing free space would cross the corroborated container end.
func (d *compound) inspect(h []byte) (int64, error) {
	d.major = u16(h, 26)
	d.unit = 1 << u16(h, 30)
	if d.limit < d.unit*3 {
		return 0, bad
	}
	d.max = uint32(min(d.limit/d.unit-1, int64(maxSectors)))
	tail, err := d.read(76, d.unit-76)
	if err != nil {
		return 0, err
	}
	if !zero(tail[512-76:]) {
		return 0, bad
	}
	if err := d.tables(h, tail[:512-76]); err != nil {
		return 0, err
	}
	if err := d.directories(h); err != nil {
		return 0, err
	}
	if err := d.streams(h); err != nil {
		return 0, err
	}
	high, err := d.fat.coverage(d.ctx)
	if err != nil {
		return 0, err
	}
	if high < 2 || high > d.max || d.streamCount == 0 {
		return 0, bad
	}
	return (int64(high) + 1) * d.unit, nil
}

func Check(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if v == nil || q.MaxRecord < 1 {
		return nil, c.ErrRange
	}
	w := v.Descriptor().Read
	if !w.Valid() || off < w.Offset || off >= w.End() {
		return nil, c.ErrRange
	}
	d := compound{ctx: ctx, view: v, base: off, limit: min(w.End()-off, q.MaxRecord, int64(1<<31)-1)}
	if d.limit < 76 {
		return nil, nil
	}
	h, ok, err := content.Exact(ctx, v, off, 76)
	if err != nil || !ok || !Header(h) {
		return nil, err
	}
	length, e := d.inspect(h)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m := validate.Match{End: off + 76, Codec: fmt.Sprintf("cfb-v%d", d.major), Result: "unbounded"}
	switch e {
	case nil:
		m.End = off + length
		m.Result = "structured"
		m.Reason = fmt.Sprintf("CFB v%d, %d-byte sectors, %d streams (%d small), reachable directory and exclusive sector chains to last allocation, workbook structure not established", d.major, d.unit, d.streamCount, d.smallCount)
		book, ok, err := d.workbook()
		if err != nil && err != lost {
			return nil, err
		}
		if ok {
			m.Codec = "xls-biff8"
			m.Reason = fmt.Sprintf("CFB v%d, exclusive sector chains, BIFF8 framing, %d worksheets, %d records, %d nonblank cell positions, %d shared strings, values and formulas not verified", d.major, book.Sheets, book.Records, book.Cells, book.Strings)
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
	case lost, bad, over:
		m.Reason = e.Error() + ", no supported container boundary"
	default:
		return nil, e
	}
	return []validate.Match{m}, nil
}
