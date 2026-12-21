package squashfs

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Only a page reached by traversing the length-delimited table or by a
// checked top-level page index may be the target of an on-disk reference.
type page struct {
	start, stored, want int64
	plain               bool
}

func (p page) end() int64 { return p.start + 2 + p.stored }

type table struct {
	name  string
	pages map[int64]page
	order []int64
}

func (d *disk) header(ctx context.Context, at, end int64) (page, error) {
	if at > end-3 {
		return page{}, f.ErrCorrupt
	}
	b, e := d.exact(ctx, at, 2)
	if e != nil {
		return page{}, e
	}
	val := u16(b, 0)
	p := page{start: at, stored: int64(val & 0x7fff), plain: val&0x8000 != 0}
	if p.stored == 0 || p.stored > pageSize || p.end() > end {
		return page{}, f.ErrCorrupt
	}
	return p, nil
}
func (d *disk) sequential(ctx context.Context, t *table, name string, at, end int64) error {
	if at > end {
		return f.ErrCorrupt
	}
	t.name = name
	t.pages = make(map[int64]page)
	for at < end {
		if len(t.pages) >= maxPages {
			return f.ErrBudget
		}
		p, e := d.header(ctx, at, end)
		if e != nil {
			return e
		}
		if p.end() < end {
			p.want = pageSize
		}
		t.pages[at] = p
		at = p.end()
	}
	return nil
}

// Metadata tables at the end of the filesystem have a flat, uncompressed
// index of absolute block addresses. Iterate backwards from the known end.
func (d *disk) indexed(ctx context.Context, t *table, name string, index, end, bytes int64) (int64, error) {
	n := (bytes + pageSize - 1) / pageSize
	if n > maxPages {
		return 0, f.ErrBudget
	}
	if index < d.dirs || n < 1 || index > end-8*n {
		return 0, f.ErrCorrupt
	}
	b, e := d.exact(ctx, index, 8*n)
	if e != nil {
		return 0, e
	}
	first := i64(b, 0)
	if first < d.dirs || first >= index {
		return 0, f.ErrCorrupt
	}
	if t == nil {
		return first, nil
	} // IDs are range-checked but not exported.
	t.name = name
	t.pages = make(map[int64]page, n)
	t.order = make([]int64, n)
	next := index
	for j := int(n) - 1; j >= 0; j-- {
		at := i64(b, j*8)
		if at < first || at >= next {
			return 0, f.ErrCorrupt
		}
		p, e := d.header(ctx, at, next)
		if e != nil {
			return 0, e
		}
		if p.end() != next {
			return 0, f.ErrCorrupt
		}
		p.want = min(int64(pageSize), bytes-int64(j)*pageSize)
		t.pages[at] = p
		t.order[j] = at
		next = at
	}
	return first, nil
}
func (d *disk) tables(ctx context.Context) error {
	end, e := d.indexed(ctx, nil, "ids", d.ids, d.used, int64(d.idCount)*4)
	if e != nil {
		return e
	}
	if d.export != -1 {
		end, e = d.indexed(ctx, &d.lookup, "export", d.export, end, int64(d.count)*8)
		if e != nil {
			return e
		}
	}
	if d.fragments > 0 {
		end, e = d.indexed(ctx, &d.fragTable, "fragments", d.frags, end, int64(d.fragments)*16)
		if e != nil {
			return e
		}
	}
	if e = d.sequential(ctx, &d.inodeTable, "inodes", d.inodes, d.dirs); e != nil {
		return e
	}
	// Every inode uses at least the common 16-byte header. A legitimate
	// image cannot declare more inodes than these pages could possibly hold.
	var capacity int64
	for _, p := range d.inodeTable.pages {
		if p.plain {
			capacity += p.stored
		} else {
			capacity += pageSize
		}
	}
	if int64(d.count)*16 > capacity {
		return f.ErrCorrupt
	}
	return d.sequential(ctx, &d.dirTable, "directories", d.dirs, end)
}

type cursor struct {
	d       *disk
	t       *table
	at, off int64
}

func (c *cursor) take(ctx context.Context, n int64) ([]byte, error) {
	if n < 0 || n > 16<<20 {
		return nil, f.ErrCorrupt
	}
	out := make([]byte, 0, min(n, pageSize))
	for n > 0 {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		p, ok := c.t.pages[c.at]
		if !ok || c.off < 0 || c.off >= pageSize {
			return nil, f.ErrCorrupt
		}
		size := p.stored
		var view f.View
		if !p.plain {
			unit := f.Unit{Codec: c.d.codec, MaxWindow: c.d.window(), Inputs: []f.EncodedRange{{Member: c.d.m.ID, Physical: p.start + 2, Length: p.stored}}, DecodedSize: pageSize, MinDecoded: 1}
			if p.want > 0 {
				unit.DecodedSize = p.want
				unit.MinDecoded = p.want
			}
			var e error
			view, e = c.d.cache.Open(ctx, c.t.name, unit, false)
			if e != nil {
				return nil, e
			}
			size = view.Descriptor().Read.Length
		}
		if size <= c.off || p.want > 0 && size != p.want {
			return nil, f.ErrCorrupt
		}
		got := min(n, size-c.off)
		var b []byte
		var e error
		if p.plain {
			b, e = c.d.exact(ctx, p.start+2+c.off, got)
		} else {
			var ok bool
			b, ok, e = f.Exact(ctx, view, c.off, got)
			if !ok && e == nil {
				e = f.ErrGap
			}
		}
		if e != nil {
			return nil, e
		}
		out = append(out, b...)
		c.off += got
		n -= got
		if c.off == size {
			c.at = p.end()
			c.off = 0
		}
	}
	return out, nil
}
func (d *disk) record(ctx context.Context, t *table, index uint32, width int64) ([]byte, error) {
	at := int64(index) * width
	if at/pageSize >= int64(len(t.order)) {
		return nil, f.ErrCorrupt
	}
	c := cursor{d: d, t: t, at: t.order[at/pageSize], off: at % pageSize}
	return c.take(ctx, width)
}
