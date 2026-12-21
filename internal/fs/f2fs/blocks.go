package f2fs

import (
	"context"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func (c *checkpoint) cached(ctx context.Context, addr uint32) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b := c.cache[addr]; b != nil {
		return b, nil
	}
	b, e := c.read(ctx, addr)
	if e != nil {
		return nil, e
	}
	if len(c.cache) >= 2048 {
		clear(c.cache)
	}
	c.cache[addr] = b
	return b, nil
}
func (c *checkpoint) natEntry(ctx context.Context, id uint32) (nodeRef, error) {
	if id < 3 || uint64(id) >= uint64(c.ssa-c.nat)/2*455 {
		return nodeRef{}, f.ErrCorrupt
	}
	if n, ok := c.nodes[id]; ok {
		return n, nil
	}
	p, e := c.natTable.Select(ctx, uint64(id)/455)
	if e != nil {
		return nodeRef{}, e
	}
	b, e := c.cached(ctx, uint32(p.Bytes.Offset/blockSize))
	if e != nil {
		return nodeRef{}, e
	}
	return nodeValue(b[id%455*9:]), nil
}
func (c *checkpoint) owner(ctx context.Context, at, nid uint32, version byte, slot int, node bool) error {
	if at < c.main {
		return f.ErrCorrupt
	}
	n := (at - c.main) / perSeg
	k := (at - c.main) % perSeg
	if n >= uint32(len(c.segmentsMap)) {
		return f.ErrCorrupt
	}
	seg := &c.segmentsMap[n]
	if !bitAt(seg.live[:], k) || (seg.kind >= 3) != node {
		return f.ErrCorrupt
	}
	page := c.active[n]
	if page == nil {
		var e error
		page, e = c.cached(ctx, c.ssa+n)
		if e != nil {
			return e
		}
		if (page[4091] == 1) != node || page[4091] > 1 {
			return f.ErrCorrupt
		}
	}
	s := page[k*7 : k*7+7]
	if u32(s, 0) != nid || !node && (s[4] != version || int(u16(s, 5)) != slot) {
		return f.ErrCorrupt
	}
	return nil
}

type page struct {
	id, address uint32
	version     byte
	b           []byte
}

func (c *checkpoint) node(ctx context.Context, nid, ino, offset uint32) (page, error) {
	n, e := c.natEntry(ctx, nid)
	if e != nil {
		return page{}, e
	}
	if n.ino != ino || n.address == 0 || n.address == math.MaxUint32 {
		return page{}, f.ErrCorrupt
	}
	if e = c.owner(ctx, n.address, nid, n.version, 0, true); e != nil {
		return page{}, e
	}
	b, e := c.read(ctx, n.address)
	if e != nil {
		return page{}, e
	}
	if u32(b, 4072) != nid || u32(b, 4076) != ino || u32(b, 4080)>>3 != offset {
		return page{}, f.ErrCorrupt
	}
	if nid == ino && c.features&inodeCRC != 0 {
		if b[3]&32 == 0 || u16(b, 360) < 12 {
			return page{}, f.ErrCorrupt
		}
		seed := crc(math.MaxUint32, c.uuid[:])
		seed = crc(seed, b[4072:4076])
		seed = crc(seed, b[68:72])
		sum := crc(crc(crc(seed, b[:368]), []byte{0, 0, 0, 0}), b[372:])
		if sum != u32(b, 368) {
			return page{}, f.ErrCorrupt
		}
	}
	return page{nid, n.address, n.version, b}, nil
}

type inode struct {
	page
	kind               uint16
	links, parent, gen uint32
	size               int64
	start, limit       int
}

func (c *checkpoint) inode(ctx context.Context, id uint32) (inode, error) {
	p, e := c.node(ctx, id, id, 0)
	if e != nil {
		return inode{}, e
	}
	b := p.b
	x := inode{page: p, kind: u16(b, 0) >> 12, links: u32(b, 12), parent: u32(b, 84), gen: u32(b, 68), size: int64(u64(b, 16)), start: 360, limit: 4052}
	if x.links == 0 || x.size < 0 || u64(b, 24) == 0 || b[3]&^byte(0x3f) != 0 || b[3]&6 == 6 || b[3]&2 != 0 && x.kind != 8 || b[3]&4 != 0 && x.kind != 4 {
		return inode{}, f.ErrCorrupt
	}
	if u32(b, 80)&(0x4|0x800|0x100000|0x40000000) != 0 {
		return inode{}, f.ErrCorrupt
	}
	if b[3]&32 != 0 {
		n := int(u16(b, 360))
		if c.features&extraAttr == 0 || n < 4 || n%4 != 0 || n > 36 {
			return inode{}, f.ErrCorrupt
		}
		x.start += n
	}
	if c.features&flexAttr != 0 {
		if b[3]&32 == 0 {
			return inode{}, f.ErrCorrupt
		}
		x.limit -= int(u16(b, 362)) * 4
	} else if b[3]&5 != 0 {
		x.limit -= 200
	}
	if x.start+4 > x.limit {
		return inode{}, f.ErrCorrupt
	}
	return x, nil
}
