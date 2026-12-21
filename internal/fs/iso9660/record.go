package iso9660

import (
	"bytes"
	"context"
	"slices"

	media "github.com/zorrozou/dre/internal/media/iso9660"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type record struct {
	at, start, size int64
	flags           byte
	label           string
	use             []byte
}

func (r record) dir() bool  { return r.flags&2 != 0 }
func (r record) more() bool { return r.flags&128 != 0 }

func decodeRecord(b []byte, at, total int64) (record, bool) {
	var x record
	if len(b) < 34 || len(b) != int(b[0]) || b[1] != 0 || b[26] != 0 || b[27] != 0 || b[25]&0x78 != 0 {
		return x, false
	}
	n := int(b[32])
	end := 33 + n
	if n == 0 || end > len(b) {
		return x, false
	}
	x.label = string(b[33:end])
	if n%2 == 0 {
		if end >= len(b) || b[end] != 0 {
			return x, false
		}
		end++
	}
	loc, a := media.Both32(b[2:])
	size, c := media.Both32(b[10:])
	volume, d := media.Both16(b[28:])
	if !a || !c || !d || volume != 1 || loc*block > total-size {
		return x, false
	}
	x.at, x.start, x.size = at, loc*block, size
	x.flags = b[25]
	if x.dir() && (x.more() || size == 0 || size%block != 0 || x.flags&4 != 0) {
		return x, false
	}
	if x.more() && (size == 0 || size%block != 0) {
		return x, false
	}
	x.use = slices.Clone(b[end:])
	return x, true
}

func parseDirectory(ctx context.Context, b []byte, at, total int64) ([]record, error) {
	if len(b) == 0 || len(b)%block != 0 || at < 0 || at > total-int64(len(b)) {
		return nil, f.ErrCorrupt
	}
	var rows []record
	for p := 0; p < len(b); {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		n := int(b[p])
		left := block - p%block
		if n == 0 {
			if bytes.Count(b[p:p+left], []byte{0}) != left {
				return nil, f.ErrCorrupt
			}
			p += left
			continue
		}
		if n > left || n%2 != 0 {
			return nil, f.ErrCorrupt
		}
		r, ok := decodeRecord(b[p:p+n], at+int64(p), total)
		if !ok {
			return nil, f.ErrCorrupt
		}
		if len(rows) < 2 {
			if !r.dir() || len(r.label) != 1 || int(r.label[0]) != len(rows) {
				return nil, f.ErrCorrupt
			}
		} else if r.label == "\x00" || r.label == "\x01" {
			return nil, f.ErrCorrupt
		}
		if len(rows) >= 131072 {
			return nil, f.ErrBudget
		}
		rows = append(rows, r)
		p += n
	}
	if len(rows) < 2 || rows[0].start != at || rows[0].size != int64(len(b)) {
		return nil, f.ErrCorrupt
	}
	return rows, nil
}

// Multi-extent records form one adjacent, closed chain. A missing middle
// record cannot be bridged by an identical identifier elsewhere in the tree.
func takeFile(rows []record) ([]record, bool) {
	if len(rows) == 0 || rows[0].dir() {
		return nil, false
	}
	r := rows[0]
	for i, part := range rows {
		if part.label != r.label || part.flags&0x7f != r.flags&0x7f || i >= 4096 {
			return nil, false
		}
		if !part.more() {
			if i > 0 && part.size == 0 {
				return nil, false
			}
			return rows[:i+1], true
		}
	}
	return nil, false
}
