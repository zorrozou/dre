package binary

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
	"github.com/zorrozou/dre/internal/validate/xlsx"
)

// Use the end record as the scan marker. One archive can have many
// thousands of local headers. Each is evidence, not another archive.
const ZIPEnd = "PK\x05\x06"
const zipEntries = 1 << 17

func ZIPEndHeader(b []byte) bool {
	return len(b) >= 22 && string(b[:4]) == ZIPEnd && le.Uint32(b[4:]) == 0 && le.Uint16(b[8:]) == le.Uint16(b[10:])
}

func zipField(v uint32, w uint64) bool { return v == math.MaxUint32 || uint64(v) == w }

// ZIP supports single-disk archives with a contiguous directory. Require
// both the relative offsets and the physical end record to agree before
// attributing any bytes in front of a scan hit to the candidate.
func ZIP(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return zipEnd(ctx, v, off, q, nil)
}

func zipEnd(ctx context.Context, v content.View, off int64, q c.Request, check *prefixZIPCheck) ([]validate.Match, error) {
	return zipEndWithSearch(ctx, v, off, q, check, nil)
}

func zipEndWithSearch(ctx context.Context, v content.View, off int64, q c.Request, check *prefixZIPCheck, find *workbookSearch) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "zip")
	if e != nil {
		return nil, e
	}
	if check != nil {
		if off < 0 || q.MaxRecord <= off {
			return nil, c.ErrRange
		}
		s.limit = min(s.limit, q.MaxRecord-off)
	}
	end, ok, e := s.read(0, 22)
	if e != nil || !ok || !ZIPEndHeader(end) {
		return nil, e
	}
	tail := 22 + int64(le.Uint16(end[20:]))
	uncertain := func() ([]validate.Match, error) {
		return s.result(22, "unbounded", "ZIP directory, start, declared end or supported single-volume layout unavailable")
	}
	if tail > s.limit {
		return uncertain()
	}
	available := min(off-v.Descriptor().Read.Offset, q.MaxRecord-tail)
	count, sz, pos := uint64(le.Uint16(end[10:])), uint64(le.Uint32(end[12:])), uint64(le.Uint32(end[16:]))
	extra := int64(0)
	if available >= 20 {
		loc, ok, e := content.Exact(ctx, v, off-20, 20)
		if e != nil {
			return nil, e
		}
		if ok && string(loc[:4]) == "PK\x06\x07" {
			if available < 76 || le.Uint32(loc[4:]) != 0 || le.Uint32(loc[16:]) != 1 {
				return uncertain()
			}
			x, ok, e := content.Exact(ctx, v, off-76, 56)
			if e != nil {
				return nil, e
			}
			if !ok || string(x[:4]) != "PK\x06\x06" || le.Uint64(x[4:]) != 44 || le.Uint64(x[16:]) != 0 || le.Uint64(x[24:]) != le.Uint64(x[32:]) {
				return uncertain()
			}
			n, bytes, offset := le.Uint64(x[32:]), le.Uint64(x[40:]), le.Uint64(x[48:])
			if count != math.MaxUint16 && count != n || !zipField(uint32(sz), bytes) || !zipField(uint32(pos), offset) || offset > uint64(available-76) || bytes > uint64(available-76)-offset || le.Uint64(loc[8:]) != offset+bytes {
				return uncertain()
			}
			extra, count, sz, pos = 76, n, bytes, offset
			s.codec = "zip64"
		}
	}
	if pos > uint64(available-extra) || sz > uint64(available-extra)-pos || count > zipEntries || count > sz/47 || count > pos/31 {
		return uncertain()
	}
	if count == 0 && (pos != 0 || sz != 0) {
		return uncertain()
	}
	back := int64(pos+sz) + extra
	s.off -= back
	s.limit = back + tail
	s.anchor = back
	result := func(state, msg string) ([]validate.Match, error) {
		matches, err := s.result(s.limit, state, msg)
		if err == nil {
			matches[0].Back = back
		}
		return matches, err
	}
	if find != nil && (s.off != 0 || s.limit != q.MaxRecord || check != nil) {
		return nil, nil
	}
	if count == 0 {
		return result("structured", "single-volume empty ZIP end record and comment length, no payload checksum")
	}
	if check != nil {
		// Require the discovered archive to start at logical zero. A
		// valid nested ZIP in a stored member does not prove the parent.
		if s.off != 0 {
			return nil, nil
		}
		if back > check.limits.DirectoryWork {
			return nil, c.ErrBudget
		}
		check.limits.DirectoryWork -= back
	}
	// The ext4 prefix proof consumes only ZIP evidence. Do not change
	// its limits, identification or work when adding workbook evidence.
	var workbook *xlsx.Probe
	if check == nil {
		workbook = xlsx.New(count)
	}
	files, ok, e := s.zipDirectory(int64(pos), int64(sz), int(count), workbook)
	if e != nil {
		return nil, e
	}
	if !ok {
		// Don't assign an arbitrary preceding region to a malformed trailer.
		return []validate.Match{{End: off + 22, Codec: s.codec, Result: "unbounded", Reason: "ZIP directory and local records disagree or are incomplete"}}, nil
	}
	if check != nil {
		// Reserve the sum of declared output up front. checkZIP separately
		// enforces each size and stops at the first mismatched byte.
		var total int64
		for _, z := range files {
			if z.plain > uint64(q.MaxExpanded-total) {
				check.limited = true
				return result("unbounded", "ZIP payloads exceed the expanded byte limit")
			}
			total += int64(z.plain)
		}
		if total > check.limits.Expanded {
			return nil, c.ErrBudget
		}
		check.limits.Expanded -= total
	}
	if find != nil {
		if !workbook.Ready() {
			return nil, nil
		}
		remaining := uint64(q.MaxExpanded)
		for _, z := range files {
			if z.plain > remaining {
				return nil, c.ErrBudget
			}
			remaining -= z.plain
		}
		// Reserve the complete declared size before decoding any member.
		// A later format rejection still consumes this reservation.
		*find.remaining = int64(remaining)
		workbook.Search(find.query)
		// Only the optional query needs ordering. Local ranges and the
		// directory have already been verified in physical address order.
		sort.SliceStable(files, func(i, j int) bool {
			return !workbook.WorksheetPart(files[i].local) && workbook.WorksheetPart(files[j].local)
		})
	}
	state, why, e := s.checkPackage(files, q.MaxExpanded, nil, workbook)
	if e != nil {
		return nil, e
	}
	if state == "passed" {
		if detail, ok := workbook.Final(); ok {
			if find != nil {
				find.sheets, find.cells = detail.Sheets, detail.Cells
			}
			s.codec += "-xlsx"
			why += fmt.Sprintf(", XLSX structure matched, %d worksheets, %d cell records, %d shared strings, %d string references, values and formulas not verified", detail.Sheets, detail.Cells, detail.Strings, detail.References)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result(state, why)
}

type zipFile struct {
	local, data   int64
	packed, plain uint64
	crc           uint32
	flags, method uint16
}

func (s scope) zipDirectory(pos, size int64, count int, workbook *xlsx.Probe) ([]zipFile, bool, error) {
	files := make([]zipFile, 0, min(count, 2048))
	at, end := pos, pos+size
	// Charge each local header and payload once, even if a damaged
	// directory points many records at the same large extra field.
	left := pos
	for i := 0; i < count; i++ {
		if end-at < 46 {
			return nil, false, nil
		}
		h, ok, e := s.read(at, 46)
		if e != nil || !ok || string(h[:4]) != "PK\x01\x02" {
			return nil, false, e
		}
		nameLen, extraLen, comment := int64(le.Uint16(h[28:])), int64(le.Uint16(h[30:])), int64(le.Uint16(h[32:]))
		at += 46
		if nameLen == 0 || nameLen+extraLen+comment > end-at {
			return nil, false, nil
		}
		names, ok, e := s.read(at, nameLen+extraLen)
		if e != nil || !ok {
			return nil, false, e
		}
		at += nameLen + extraLen + comment
		// Central directory order need not match the physical record order.
		z, ok := zipSizes(names[nameLen:], le.Uint32(h[24:]), le.Uint32(h[20:]), le.Uint32(h[42:]), le.Uint16(h[34:]))
		if !ok || z.local < 0 || z.local >= pos || z.packed > uint64(pos-z.local) {
			return nil, false, nil
		}
		z.crc = le.Uint32(h[16:])
		z.flags, z.method = le.Uint16(h[8:]), le.Uint16(h[10:])
		if z.flags&0x2000 != 0 {
			return nil, false, nil
		}
		ok, e = s.zipLocal(&z, names[:nameLen], pos, left)
		if e != nil || !ok {
			return nil, false, e
		}
		left -= z.data - z.local + int64(z.packed)
		workbook.Register(z.local, names[:nameLen], z.plain)
		files = append(files, z)
	}
	if at != end {
		return nil, false, nil
	}
	sort.Slice(files, func(i, j int) bool { return files[i].local < files[j].local })
	if files[0].local != 0 {
		return nil, false, nil
	}
	for i, z := range files {
		next := pos
		if i+1 < len(files) {
			next = files[i+1].local
		}
		last := z.data + int64(z.packed)
		if z.flags&8 == 0 {
			if last != next {
				return nil, false, nil
			}
			continue
		}
		n := next - last
		if n != 12 && n != 16 && n != 20 && n != 24 {
			return nil, false, nil
		}
		d, ok, e := s.read(last, n)
		if e != nil || !ok || !z.descriptor(d) {
			return nil, false, e
		}
	}
	return files, true, nil
}

func (s scope) zipLocal(z *zipFile, name []byte, limit, left int64) (bool, error) {
	if limit-z.local < 30 {
		return false, nil
	}
	h, ok, e := s.read(z.local, 30)
	if e != nil || !ok || string(h[:4]) != "PK\x03\x04" || le.Uint16(h[6:]) != z.flags || le.Uint16(h[8:]) != z.method || int(le.Uint16(h[26:])) != len(name) {
		return false, e
	}
	n := int64(len(name)) + int64(le.Uint16(h[28:]))
	if n > limit-z.local-30 || left < 30+n || uint64(left-30-n) < z.packed {
		return false, nil
	}
	b, ok, e := s.read(z.local+30, n)
	if e != nil || !ok || !bytes.Equal(b[:len(name)], name) {
		return false, e
	}
	local, ok := zipSizes(b[len(name):], le.Uint32(h[22:]), le.Uint32(h[18:]), 0, 0)
	if !ok {
		return false, nil
	}
	z.data = z.local + 30 + n
	if z.packed > uint64(limit-z.data) {
		return false, nil
	}
	crc := le.Uint32(h[14:])
	if z.flags&8 != 0 {
		return (crc == 0 || crc == z.crc) && (local.plain == 0 || local.plain == z.plain) && (local.packed == 0 || local.packed == z.packed), nil
	}
	return crc == z.crc && local.plain == z.plain && local.packed == z.packed, nil
}

// ZIP64 values appear only for corresponding saturated fields. Consume
// them in specification order, including an optional disk start number.
func zipSizes(extra []byte, plain, packed, offset uint32, disk uint16) (zipFile, bool) {
	z := zipFile{plain: uint64(plain), packed: uint64(packed), local: int64(offset)}
	required := plain == math.MaxUint32 || packed == math.MaxUint32 || offset == math.MaxUint32 || disk == math.MaxUint16
	seen := false
	if disk != 0 && disk != math.MaxUint16 {
		return z, false
	}
	for len(extra) > 0 {
		if len(extra) < 4 {
			return z, false
		}
		id, n := le.Uint16(extra), int(le.Uint16(extra[2:]))
		extra = extra[4:]
		if n > len(extra) {
			return z, false
		}
		b := extra[:n]
		extra = extra[n:]
		if id != 1 {
			continue
		}
		if seen {
			return z, false
		}
		seen = true
		if plain == math.MaxUint32 {
			if len(b) < 8 {
				return z, false
			}
			z.plain = le.Uint64(b)
			b = b[8:]
		}
		if packed == math.MaxUint32 {
			if len(b) < 8 {
				return z, false
			}
			z.packed = le.Uint64(b)
			b = b[8:]
		}
		if offset == math.MaxUint32 {
			if len(b) < 8 {
				return z, false
			}
			z.local = int64(le.Uint64(b))
			b = b[8:]
		}
		if disk == math.MaxUint16 && (len(b) < 4 || le.Uint32(b) != 0) {
			return z, false
		}
	}
	return z, !required || seen
}

func (z zipFile) descriptor(b []byte) bool {
	// Length is known from the next record. A CRC can equal the optional
	// signature, so never decide the descriptor width from the CRC alone.
	if len(b) == 16 || len(b) == 24 {
		if string(b[:4]) != "PK\x07\x08" {
			return false
		}
		b = b[4:]
	}
	if le.Uint32(b) != z.crc {
		return false
	}
	if len(b) == 12 {
		return uint64(le.Uint32(b[4:])) == z.packed && uint64(le.Uint32(b[8:])) == z.plain
	}
	return le.Uint64(b[4:]) == z.packed && le.Uint64(b[12:]) == z.plain
}
