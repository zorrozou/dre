package hfsplus

import (
	"context"
	"math/bits"
	"strings"

	"github.com/zorrozou/dre/pkg/btree"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// Nodes store the start of every record followed by the free-space
// boundary in reverse order at the end of the node.
func slots(page []byte) ([][]byte, error) {
	if len(page) < 18 || len(page) > 32768 {
		return nil, f.ErrCorrupt
	}
	n := int(u16(page, 10))
	end := len(page) - 2*(n+1)
	if n == 0 || end < 14+2*n || u16(page, len(page)-2) != 14 {
		return nil, f.ErrCorrupt
	}
	out := make([][]byte, 0, n)
	first := 14
	for idx := 0; idx < n; idx++ {
		next := int(u16(page, len(page)-4-2*idx))
		if next <= first || next > end || next%2 != 0 {
			return nil, f.ErrCorrupt
		}
		out = append(out, page[first:next:next])
		first = next
	}
	return out, nil
}

type pageReader struct {
	src             f.View
	catalog, binary bool
	length          int64
	total           uint32
	inUse           []byte
	nodes           uint32
}

func (p *pageReader) allocated(id uint64) bool {
	return id < uint64(p.total) && int(id/8) < len(p.inUse) && p.inUse[id/8]&(128>>(id%8)) != 0
}
func (p *pageReader) page(ctx context.Context, id uint64) ([]byte, error) {
	if id >= uint64(p.total) {
		return nil, f.ErrCorrupt
	}
	if int64(p.nodes+1)*p.length > 64<<20 {
		return nil, f.ErrBudget
	}
	p.nodes++
	b, ok, e := f.Exact(ctx, p.src, int64(id)*p.length, p.length)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}
func (p *pageReader) read(ctx context.Context, id uint64) (btree.LinkedPage[[]byte], error) {
	var node btree.LinkedPage[[]byte]
	if id == 0 || !p.allocated(id) {
		return node, f.ErrCorrupt
	}
	b, e := p.page(ctx, id)
	if e != nil {
		return node, e
	}
	rows, e := slots(b)
	if e != nil {
		return node, e
	}
	node.Level = int(b[9])
	node.Previous = uint64(u32(b, 4))
	node.Next = uint64(u32(b, 0))
	if node.Level < 1 || node.Level == 1 && b[8] != 0xff || node.Level > 1 && b[8] != 0 {
		return node, f.ErrCorrupt
	}
	for _, row := range rows {
		k := int(u16(row, 0))
		if k+2 > len(row) || k%2 != 0 {
			return node, f.ErrCorrupt
		}
		key, record := row[2:2+k], row[2+k:]
		if p.catalog {
			if k < 6 || k > 516 || int(u16(key, 4))*2+6 != k || u32(key, 0) == 0 {
				return node, f.ErrCorrupt
			}
		} else {
			if k != 10 || key[1] != 0 || key[0] != 0 && key[0] != 0xff || u32(key, 2) == 0 {
				return node, f.ErrCorrupt
			}
		}
		node.Keys = append(node.Keys, string(key))
		if node.Level > 1 {
			if len(record) != 4 {
				return node, f.ErrCorrupt
			}
			node.Children = append(node.Children, uint64(u32(record, 0)))
		} else {
			if len(record) < 2 {
				return node, f.ErrCorrupt
			}
			node.Values = append(node.Values, record)
		}
	}
	return node, nil
}

func lessExtent(a, b string) bool {
	if a[2:6] != b[2:6] {
		return a[2:6] < b[2:6]
	}
	if a[0] != b[0] {
		return a[0] < b[0]
	}
	return a[6:] < b[6:]
}
func lessBinary(a, b string) bool {
	if a[:4] != b[:4] {
		return a[:4] < b[:4]
	}
	// Catalog decoding already checks the 255-unit limit and even length.
	order, _ := names.BinaryOrder(names.UTF16BE)
	cmp, known := order.Compare(a[6:], b[6:])
	return known && cmp < 0
}

func (d *disk) walk(ctx context.Context, src f.View, catalog bool, emit func(key string, row []byte) error) error {
	raw, ok, err := f.Exact(ctx, src, 0, 64)
	if err != nil {
		return err
	}
	if !ok {
		return f.ErrGap
	}
	p := pageReader{src: src, catalog: catalog, length: int64(u16(raw, 32)), total: u32(raw, 36)}
	if p.length < 512 || p.length > 32768 || p.length&(p.length-1) != 0 || catalog && p.length < 4096 || p.total == 0 || int64(p.total)*p.length != src.Descriptor().Read.Length {
		return f.ErrCorrupt
	}
	if p.total > 1<<24 {
		return f.ErrBudget
	}
	h, e := p.page(ctx, 0)
	if e != nil {
		return e
	}
	records, e := slots(h)
	if e != nil || len(records) != 3 || h[8] != 1 || h[9] != 0 || u32(h, 4) != 0 || len(records[0]) != 106 || len(records[1]) != 128 {
		return f.ErrCorrupt
	}
	free := u32(h, 40)
	flags := u32(h, 52)
	if free >= p.total || flags&2 == 0 || flags&^uint32(7) != 0 || h[50] != 0 {
		return f.ErrCorrupt
	}
	if catalog {
		if u16(h, 34) != 516 || flags&4 == 0 {
			return f.ErrCorrupt
		}
		p.binary = h[51] == 0xbc
		if p.binary && d.header[1] != 'X' || !p.binary && h[51] != 0xcf && h[51] != 0 {
			return f.ErrCorrupt
		}
	} else if u16(h, 34) != 10 || flags&4 != 0 {
		return f.ErrCorrupt
	}
	p.inUse = append(p.inUse, records[2]...)
	mapNodes := map[uint64]bool{0: true}
	for id := uint64(u32(h, 0)); id != 0; {
		if mapNodes[id] || int64(len(p.inUse))*8 >= int64(p.total) {
			return f.ErrCorrupt
		}
		mapNodes[id] = true
		b, e := p.page(ctx, id)
		if e != nil {
			return e
		}
		set, e := slots(b)
		if e != nil || len(set) != 1 || b[8] != 2 || b[9] != 0 {
			return f.ErrCorrupt
		}
		p.inUse = append(p.inUse, set[0]...)
		id = uint64(u32(b, 0))
	}
	if uint64(len(p.inUse))*8 < uint64(p.total) {
		return f.ErrCorrupt
	}
	for id := range mapNodes {
		if !p.allocated(id) {
			return f.ErrCorrupt
		}
	}
	used := uint32(0)
	for i := uint32(0); i < p.total/8; i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		used += uint32(bits.OnesCount8(p.inUse[i]))
	}
	for id := p.total / 8 * 8; id < p.total; id++ {
		if p.allocated(uint64(id)) {
			used++
		}
	}
	if used != p.total-free {
		return f.ErrCorrupt
	}
	tr := btree.Linked[[]byte]{Root: uint64(u32(h, 16)), First: uint64(u32(h, 24)), Last: uint64(u32(h, 28)), Levels: int(u16(h, 14)), Records: int(u32(h, 20)),
		Limits: btree.Limits{Depth: 32, Pages: 65536, Keys: 1 << 19}, MaxKeyBytes: 32 << 20, Read: p.read}
	if !catalog {
		tr.Less = lessExtent
	} else if p.binary {
		tr.Less = lessBinary
	}
	var prior string
	e = tr.Walk(ctx, func(_ uint64, keys []string, rows [][]byte) error {
		for i, key := range keys {
			if e := ctx.Err(); e != nil {
				return e
			}
			if catalog && prior != "" && strings.Compare(prior[:4], key[:4]) > 0 {
				return f.ErrCorrupt
			}
			if err := emit(key, rows[i]); err != nil {
				return err
			}
			prior = key
		}
		return nil
	})
	if e == btree.ErrLimit {
		return f.ErrBudget
	}
	if e != nil {
		return e
	}
	if used != p.nodes {
		return f.ErrCorrupt
	}
	return nil
}
