package cfb

import (
	"slices"
	"unicode"
	"unicode/utf16"
)

const (
	storage = 1
	stream  = 2
	root    = 5
)

type entry struct {
	key                       []uint16
	color, kind               byte
	left, right, child, first uint32
	parent                    uint32
	size                      int64
	chain                     []uint32
}

// Order by encoded length, then by one simple uppercase UTF-16 unit
// at a time. A surrogate pair must be well formed, and is not folded.
func dirKey(b []byte, n int) ([]uint16, error) {
	if n < 4 || n > 64 || n&1 != 0 || u16(b, n-2) != 0 {
		return nil, bad
	}
	out := make([]uint16, 0, n/2-1)
	for i := 0; i < n-2; i += 2 {
		u := u16(b, i)
		switch u {
		case 0, '/', '\\', ':', '!':
			return nil, bad
		}
		if utf16.IsSurrogate(rune(u)) {
			if u >= 0xdc00 || i+2 >= n-2 {
				return nil, bad
			}
			next := u16(b, i+2)
			if next < 0xdc00 || next >= 0xe000 {
				return nil, bad
			}
			out = append(out, u, next)
			i += 2
			continue
		}
		upper := unicode.ToUpper(rune(u))
		if upper > 0xffff {
			return nil, bad
		}
		out = append(out, uint16(upper))
	}
	return out, nil
}

func compare(a, b []uint16) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return slices.Compare(a, b)
}
func (d *compound) record(b []byte, first bool) (entry, error) {
	var r entry
	n := int(u16(b, 64))
	r.kind, r.color = b[66], b[67]
	if first != (r.kind == root) {
		return r, bad
	}
	if r.kind == 0 {
		if n != 0 {
			return r, bad
		}
		return r, nil
	}
	key, err := dirKey(b, n)
	if err != nil || r.color > 1 {
		return r, bad
	}
	r.key = key
	r.left, r.right, r.child = u32(b, 68), u32(b, 72), u32(b, 76)
	r.first = u32(b, 116)
	r.size = int64(le.Uint64(b[120:]))
	if r.size < 0 || r.size > d.limit {
		return r, bad
	}
	switch r.kind {
	case root:
		if n != 22 || string(b[:20]) != "R\x00o\x00o\x00t\x00 \x00E\x00n\x00t\x00r\x00y\x00" ||
			r.left != free || r.right != free || r.color != 1 || !zero(b[100:108]) {
			return r, bad
		}
	case storage:
		if r.first != 0 || r.size != 0 {
			return r, bad
		}
	case stream:
		if r.child != free || !zero(b[80:96]) || !zero(b[100:116]) {
			return r, bad
		}
	default:
		return r, bad
	}
	return r, nil
}

// Follow both storage and sibling edges. The depth limit applies to
// their combined path. All live records must be reached exactly once.
func (d *compound) directories(h []byte) error {
	limit := maxDirectory / (int(d.unit) / 128)
	ids, err := d.fat.walk(d.ctx, u32(h, 48), limit)
	if err != nil {
		return err
	}
	if len(ids) == 0 || d.major == 4 && len(ids) != int(u32(h, 40)) {
		return bad
	}
	d.directory = make([]entry, 0, len(ids)*int(d.unit)/128)
	active := 0
	for _, id := range ids {
		b, e := d.sector(id)
		if e != nil {
			return e
		}
		for i := 0; i < len(b); i += 128 {
			r, e := d.record(b[i:i+128], len(d.directory) == 0)
			if e != nil {
				return e
			}
			d.directory = append(d.directory, r)
			if r.kind != 0 {
				active++
			}
		}
	}
	seen := make([]bool, len(d.directory))
	seen[0] = true
	reached := 1
	var walk func(uint32, uint32, []uint16, []uint16, int, bool) error
	walk = func(ix, owner uint32, lower, upper []uint16, depth int, black bool) error {
		if ix == free {
			return nil
		}
		if e := d.ctx.Err(); e != nil {
			return e
		}
		if depth > maxDepth {
			return over
		}
		if uint64(ix) >= uint64(len(seen)) || seen[ix] {
			return bad
		}
		r := &d.directory[ix]
		if r.kind == 0 || black && r.color == 0 || lower != nil && compare(r.key, lower) <= 0 || upper != nil && compare(r.key, upper) >= 0 {
			return bad
		}
		seen[ix] = true
		r.parent = owner
		reached++
		if e := walk(r.left, owner, lower, r.key, depth+1, r.color == 0); e != nil {
			return e
		}
		if e := walk(r.right, owner, r.key, upper, depth+1, r.color == 0); e != nil {
			return e
		}
		return walk(r.child, ix, nil, nil, depth+1, true)
	}
	if e := walk(d.directory[0].child, 0, nil, nil, 1, true); e != nil {
		return e
	}
	if reached != active {
		return bad
	}
	return nil
}
