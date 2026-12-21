package erofs

import (
	"context"
	"fmt"
	"math"

	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

const (
	regular    = 1
	folder     = 2
	maxEntries = 1 << 17
	maxClaims  = 1 << 19
)

type inode struct {
	nid                  uint64
	at, end, size        int64
	number, links, start uint32
	layout, kind         int
	refs                 []f.Link
	runs                 []f.Run
	claims               []u.Claim
	external             bool
	unsupported          bool
}

func (d *disk) node(ctx context.Context, nid uint64) (*inode, error) {
	if nid > uint64((d.size-d.meta-32)/32) {
		return nil, f.ErrCorrupt
	}
	pos := d.meta + int64(nid)*32
	if pos < max(recordBase, d.headerEnd) {
		return nil, f.ErrCorrupt
	}
	b, e := d.exact(ctx, pos, 32)
	if e != nil {
		return nil, e
	}
	flags := u16(b)
	if flags & ^uint16(15) != 0 {
		return nil, f.ErrCorrupt
	}
	n := &inode{nid: nid, at: pos, end: pos + 32, layout: int(flags >> 1), number: u32(b[20:]), start: u32(b[16:])}
	switch u16(b[4:]) >> 12 {
	case 8:
		n.kind = regular
	case 4:
		n.kind = folder
	case 2:
		n.kind = 3
	case 6:
		n.kind = 4
	case 1:
		n.kind = 5
	case 12:
		n.kind = 6
	case 10:
		n.kind = 7
	default:
		return nil, f.ErrCorrupt
	}
	if flags&1 == 0 {
		n.size = int64(u32(b[8:]))
		n.links = uint32(u16(b[6:]))
	} else {
		ext, e := d.exact(ctx, pos+32, 32)
		if e != nil {
			return nil, e
		}
		n.size = int64(u64(b[8:]))
		n.links = u32(ext[12:])
		n.end += 32
		if u16(b[6:]) != 0 || u32(ext[8:]) >= 1000000000 {
			return nil, f.ErrCorrupt
		}
	}
	if n.links == 0 || n.size < 0 || n.size > 1<<48 {
		return nil, f.ErrCorrupt
	}
	if count := int64(u16(b[2:])); count != 0 {
		n.end += 8 + 4*count
	}
	if n.end > d.size {
		return nil, f.ErrCorrupt
	}
	switch n.layout {
	case 0, 2:
		if n.layout == 2 {
			tail := n.size % d.unit
			if tail == 0 || n.end%d.unit+tail > d.unit || n.end > d.size-tail {
				return nil, f.ErrCorrupt
			}
			n.end += tail
		}
		if n.kind == folder || n.kind == regular || n.kind == 7 {
			e = d.plain(n)
		}
	case 4:
		if n.kind != regular || d.flags&4 == 0 {
			return nil, f.ErrCorrupt
		}
		e = d.chunks(ctx, n)
	case 1, 3:
		e = d.compressed(ctx, n)
	default:
		return nil, f.ErrCorrupt
	}
	if e != nil {
		return nil, e
	}
	return n, nil
}
func (d *disk) plain(n *inode) error {
	tail := int64(0)
	if n.layout == 2 {
		tail = n.size % d.unit
	}
	main := n.size - tail
	if main > 0 {
		r := f.Run{Span: f.Span{Length: main}}
		if n.start == math.MaxUint32 {
			if n.layout != 0 || n.kind != regular {
				return f.ErrCorrupt
			}
			r.State = f.Zero
			r.Reason = "EROFS null start block"
		} else {
			r.State = f.Data
			r.Member = d.m.ID
			r.Physical = int64(n.start) * d.unit
			allocated := round(main, d.unit)
			if r.Physical < d.unit || r.Physical > d.size-allocated {
				return f.ErrCorrupt
			}
			n.claims = append(n.claims, u.Claim{Member: r.Member, Span: f.Span{Offset: r.Physical, Length: allocated}})
		}
		n.runs = append(n.runs, r)
	}
	if tail > 0 {
		n.runs = append(n.runs, f.Run{State: f.Data, Member: d.m.ID, Physical: n.end - tail, Reason: "EROFS inline tail", Span: f.Span{Offset: main, Length: tail}})
	}
	return nil
}
func (d *disk) chunks(ctx context.Context, n *inode) error {
	if n.start & ^uint32(63) != 0 {
		return f.ErrCorrupt
	}
	unit := d.unit << (n.start & 31)
	width := int64(4)
	if n.start&32 != 0 {
		width = 8
	}
	if n.size == 0 {
		return nil
	}
	count := 1 + (n.size-1)/unit
	if count > 1<<18 {
		return f.ErrBudget
	}
	at := round(n.end, width)
	n.end = at + count*width
	b, e := d.exact(ctx, at, count*width)
	if e != nil {
		return e
	}
	refs := make([]cluster.Chunk, count)
	for i := range refs {
		if e := ctx.Err(); e != nil {
			return e
		}
		item := b[int64(i)*width:][:width]
		var dev uint32
		if width == 8 {
			if u16(item) != 0 {
				return f.ErrCorrupt
			}
			dev = uint32(u16(item[2:]))
		}
		address := u32(item[width-4:])
		if address == math.MaxUint32 {
			if dev != 0 {
				return f.ErrCorrupt
			}
			refs[i] = cluster.Chunk{State: f.Zero, Reason: "EROFS sparse chunk marker"}
			continue
		}
		if dev >= uint32(len(d.devices)) {
			return f.ErrCorrupt
		}
		m := d.devices[dev]
		physical := int64(address) * d.unit
		allocation := round(min(unit, n.size-int64(i)*unit), d.unit)
		if physical > m.Size-allocation {
			return f.ErrCorrupt
		}
		if dev != 0 {
			n.external = true
		}
		refs[i] = cluster.Chunk{State: f.Data, Device: dev, Physical: physical}
		// A chunk index, unlike a flat extent, permits repeated references.
		share := fmt.Sprintf("erofs-chunk-%d-%d-%d", dev, address, unit)
		n.claims = append(n.claims, u.Claim{Member: m.Member, Span: f.Span{Offset: physical, Length: allocation}, Share: share})
	}
	n.runs, e = cluster.MapChunks(ctx, d.v, n.size, unit, d.devices, refs)
	return e
}

func (d *disk) object(n *inode) f.Object {
	o := f.Object{Key: f.Key{Volume: d.id, Object: id(n.nid)}, Links: n.refs, Runs: n.runs, Status: f.Live, Size: n.size}
	o.Evidence = []f.Finding{{Check: "EROFS inode", Result: "mapped", Reason: fmt.Sprintf("inode byte %d, serial %d, layout %d, %d named links; file data has no independent checksum", n.at, n.number, n.layout, n.links)}}
	for _, r := range n.runs {
		if r.Unit != nil && r.Unit.Codec == "deflate" {
			o.Evidence = append(o.Evidence, f.Finding{Check: "EROFS DEFLATE window", Result: "observed", Reason: fmt.Sprintf("window bits field %d, raw decoder limit 32768 bytes, smaller distances not independently enforced", d.compression.deflateBits)})
			break
		}
	}
	if n.external {
		o.Evidence = append(o.Evidence, f.Finding{Check: "EROFS auxiliary device", Result: "observed", Reason: "explicit slot binding and device length only; compare independently recorded member digest before trusting identity"})
	}
	return o
}
