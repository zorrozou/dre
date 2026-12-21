package cramfs

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	direct = 1 << 30
	raw    = 1 << 31
)

// An ordinary word denotes an exclusive byte end. A direct word denotes
// a 4-byte-unit start. Keep the true end so an ordinary word following
// a direct word starts after its payload (including any size prefix).
func (d *disk) mapPages(ctx context.Context, n inode, page int64, ambiguous bool) ([]f.Run, error) {
	count := (n.size + page - 1) / page
	if e := d.claim(n.start, count*4); e != nil {
		return nil, e
	}
	b, e := d.exact(ctx, n.start, count*4)
	if e != nil {
		return nil, e
	}
	next := n.start + count*4
	runs := make([]f.Run, 0, count)
	for i := int64(0); i < count; i++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		word := d.order.Uint32(b[4*i:])
		plain, absolute := word&raw != 0, word&direct != 0
		if (plain || absolute) && d.flags&extended == 0 {
			return nil, f.ErrCorrupt
		}
		value := int64(word & ^uint32(raw|direct))
		r := f.Run{Span: f.Span{Offset: i * page, Length: min(page, n.size-i*page)}}
		start, end := next, value
		if absolute {
			start = value * 4
			if plain {
				// For full-length aligned final direct pages, tail semantics
				// differ between readers. Do not manufacture file bytes.
				if ambiguous || i+1 == count && r.Length == page {
					return nil, f.ErrCorrupt
				}
				end = start + r.Length
			} else {
				if e := d.claim(start, 2); e != nil {
					return nil, e
				}
				prefix, e := d.exact(ctx, start, 2)
				if e != nil {
					return nil, e
				}
				start += 2
				end = start + int64(d.order.Uint16(prefix))
			}
		}
		next = end
		length := end - start
		switch {
		case length == 0 && d.flags&holes != 0 && !absolute && !plain:
			r.State = f.Zero
			r.Reason = "CramFS hole, repeated page boundary"
			runs = append(runs, r)
			continue
		case length <= 0 || length > 2*page || plain && length != r.Length:
			return nil, f.ErrCorrupt
		}
		if e := d.claim(start, length); e != nil {
			return nil, e
		}
		if plain {
			r.State, r.Member, r.Physical = f.Data, d.m.ID, start
			r.Reason = "CramFS uncompressed page"
		} else {
			r.State = f.Decoded
			r.Unit = &f.Unit{Codec: "zlib", DecodedSize: r.Length, Inputs: []f.EncodedRange{{Member: d.m.ID, Physical: start, Length: length}}}
		}
		runs = append(runs, r)
	}
	return runs, nil
}
