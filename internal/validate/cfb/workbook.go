package cfb

import (
	"bufio"
	"io"
	"slices"

	"github.com/zorrozou/dre/internal/validate/biff"
	"github.com/zorrozou/dre/internal/validate/cells"
)

// Allocation was validated before opening a stream. Never seek between
// sectors by assuming that a logical successor is physically adjacent.
type streamReader struct {
	doc *compound
	row *entry
	pos int64
}

func (r *streamReader) location(pos int64) (int64, int64, bool) {
	d := r.doc
	size := d.unit
	mini := r.row.size < cutoff
	if mini {
		size = miniBytes
	}
	sector := pos / size
	if pos < 0 || pos >= r.row.size || sector >= int64(len(r.row.chain)) {
		return 0, 0, false
	}
	id := r.row.chain[sector]
	offset := pos % size
	remaining := min(size-offset, r.row.size-pos)
	if mini {
		byteAt := int64(id)*miniBytes + offset
		page := byteAt / d.unit
		if page >= int64(len(d.root)) {
			return 0, 0, false
		}
		id = d.root[page]
		offset = byteAt % d.unit
	}
	if id >= d.max {
		return 0, 0, false
	}
	return (int64(id)+1)*d.unit + offset, remaining, true
}

func (r *streamReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.row.size {
		return 0, io.EOF
	}
	at, n, ok := r.location(r.pos)
	if !ok {
		return 0, bad
	}
	maxRead := min(int64(len(p)), int64(64<<10))
	for n < maxRead && r.pos+n < r.row.size {
		next, size, ok := r.location(r.pos + n)
		if !ok {
			return 0, bad
		}
		if next != at+n {
			break
		}
		n += size
	}
	b, e := r.doc.read(at, min(n, maxRead))
	if e != nil {
		return 0, e
	}
	written := copy(p, b)
	r.pos += int64(written)
	return written, nil
}

func (d *compound) workbook() (biff.Stats, bool, error) { return d.queryWorkbook(nil) }

func (d *compound) queryWorkbook(q *cells.Search) (biff.Stats, bool, error) {
	key := []uint16{'W', 'O', 'R', 'K', 'B', 'O', 'O', 'K'}
	for i := 1; i < len(d.directory); i++ {
		r := &d.directory[i]
		if r.kind != stream || r.parent != 0 || !slices.Equal(r.key, key) {
			continue
		}
		reader := bufio.NewReaderSize(&streamReader{doc: d, row: r}, 32<<10)
		return biff.Inspect(d.ctx, reader, r.size, q)
	}
	return biff.Stats{}, false, nil
}
