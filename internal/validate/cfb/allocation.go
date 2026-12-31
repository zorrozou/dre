package cfb

import "context"

type allocation struct {
	table []uint32
	used  []bool
}

// A single claim across metadata and every stream catches duplicates,
// loops, shared tails and stream links into the allocator itself.
func (a *allocation) claim(i uint32) bool {
	if uint64(i) >= uint64(len(a.used)) || a.used[i] {
		return false
	}
	a.used[i] = true
	return true
}

// Follow the entire chain. Even a chain with sufficient data is not
// accepted if a final pointer leads into another sector.
func (a *allocation) walk(ctx context.Context, first uint32, limit int) ([]uint32, error) {
	var result []uint32
	for i := first; i != end; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(result) >= limit || !a.claim(i) {
			return nil, bad
		}
		result = append(result, i)
		i = a.table[i]
	}
	return result, nil
}

func (a *allocation) exact(ctx context.Context, first uint32, count int64) ([]uint32, error) {
	if count < 0 || count > int64(len(a.used)) {
		return nil, bad
	}
	ids, e := a.walk(ctx, first, int(count))
	if e != nil {
		return nil, e
	}
	if int64(len(ids)) != count {
		return nil, bad
	}
	return ids, nil
}

// Only compact containers are supported. Every physical sector before
// the final allocation must be accounted for. Free tail entries in the
// final FAT page are never taken as evidence of more bytes.
func (a *allocation) coverage(ctx context.Context) (uint32, error) {
	high := 0
	for i, next := range a.table {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		taken := i < len(a.used) && a.used[i]
		if taken != (next != free) {
			return 0, bad
		}
		if taken {
			if high != i {
				return 0, bad
			}
			high++
		}
	}
	return uint32(high), nil
}

func (d *compound) tables(h, first []byte) error {
	n := int64(u32(h, 44))
	per := d.unit / 4
	extra := int64(u32(h, 72))
	need := (max(n-109, int64(0)) + per - 2) / (per - 1)
	if n < 1 || extra != need || n+extra >= int64(d.max) || n*per > maxSectors {
		return bad
	}
	length := n * per
	d.max = min(d.max, uint32(length))
	a := &d.fat
	a.used = make([]bool, d.max)
	var ids, difat []uint32
	add := func(b []byte) error {
		for i := 0; i < len(b); i += 4 {
			id := u32(b, i)
			if int64(len(ids)) < n {
				if !a.claim(id) {
					return bad
				}
				ids = append(ids, id)
			} else if id != free {
				return bad
			}
		}
		return nil
	}
	if err := add(first); err != nil {
		return err
	}
	next := u32(h, 68)
	for i := int64(0); i < extra; i++ {
		if !a.claim(next) {
			return bad
		}
		difat = append(difat, next)
		b, e := d.sector(next)
		if e != nil {
			return e
		}
		if err := add(b[:len(b)-4]); err != nil {
			return err
		}
		next = u32(b, len(b)-4)
	}
	if next != end || int64(len(ids)) != n {
		return bad
	}
	a.table = make([]uint32, 0, length)
	for _, id := range ids {
		b, e := d.sector(id)
		if e != nil {
			return e
		}
		for i := 0; i < len(b); i += 4 {
			a.table = append(a.table, u32(b, i))
		}
	}
	for _, i := range ids {
		if a.table[i] != fatSector {
			return bad
		}
	}
	for _, i := range difat {
		if a.table[i] != difSector {
			return bad
		}
	}
	return nil
}

func (d *compound) streams(h []byte) error {
	ctx := d.ctx
	r := d.directory[0]
	if r.size%miniBytes != 0 {
		return bad
	}
	miniCount := r.size / miniBytes
	if miniCount > maxSectors {
		return over
	}
	var e error
	d.root, e = d.fat.exact(ctx, r.first, (r.size+d.unit-1)/d.unit)
	if e != nil {
		return e
	}
	n := int64(u32(h, 64))
	if n != (miniCount*4+d.unit-1)/d.unit {
		return bad
	}
	pages, e := d.fat.exact(ctx, u32(h, 60), n)
	if e != nil {
		return e
	}
	d.mini = allocation{table: make([]uint32, 0, n*d.unit/4), used: make([]bool, miniCount)}
	for _, num := range pages {
		b, e := d.sector(num)
		if e != nil {
			return e
		}
		for j := 0; j < len(b); j += 4 {
			d.mini.table = append(d.mini.table, u32(b, j))
		}
	}
	nonempty := false
	for i := 1; i < len(d.directory); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := &d.directory[i]
		if row.kind != stream {
			continue
		}
		d.streamCount++
		m, unit := &d.fat, d.unit
		if row.size < cutoff {
			if row.size != 0 {
				d.smallCount++
			}
			m, unit = &d.mini, miniBytes
		}
		if row.size > 0 {
			nonempty = true
		}
		row.chain, e = m.exact(ctx, row.first, (row.size+unit-1)/unit)
		if e != nil {
			return e
		}
	}
	if !nonempty {
		return bad
	}
	last, e := d.mini.coverage(ctx)
	if e != nil {
		return e
	}
	if int64(last) != miniCount {
		return bad
	}
	return nil
}
