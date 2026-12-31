package xfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	regular   = 0x8000
	directory = 0x4000
	local     = 1
	extents   = 2
	btree     = 3
)

type inode struct {
	attr               *attributeFork
	attributeCount     uint32
	releaseMapped      bool
	coreOnly           bool
	linkedCore         bool
	forkBlocks         uint64
	frames             uint16
	realtime           bool
	number, lsn, birth uint64
	mode               uint16
	format             byte
	gen, links         uint32
	size               int64
	count              uint64
	body               []byte
	v2core             []byte
}

// The on-disk core is big endian. Linux xlog inode-core items in a format-1
// log have host little endian fields, with the fork still in disk byte order.
func (d *disk) decodeCore(b []byte, number uint64, o binary.ByteOrder) (inode, error) {
	if d.v4 {
		return decodeV2(b, number, o)
	}
	var in inode
	if len(b) < 176 || o.Uint16(b) != 0x494e || b[4] != 3 || o.Uint64(b[152:]) != number || !bytes.Equal(b[160:176], d.meta) {
		return in, f.ErrCorrupt
	}
	flags2 := o.Uint64(b[120:])
	in = inode{number: number, mode: o.Uint16(b[2:]) & 0xf000, format: b[5], links: o.Uint32(b[16:]), gen: o.Uint32(b[92:]), size: int64(o.Uint64(b[56:])), lsn: o.Uint64(b[112:]), count: uint64(o.Uint32(b[76:]))}
	// Large extent counts repurpose the original data-count field
	// for the attribute fork, in disk and journal byte order respectively.
	in.attributeCount = uint32(o.Uint16(b[80:]))
	if flags2&0x10 != 0 {
		in.count = o.Uint64(b[24:])
		in.attributeCount = o.Uint32(b[76:])
	}
	if flags2&8 != 0 {
		in.birth = o.Uint64(b[144:])
	} else {
		in.birth = uint64(o.Uint32(b[144:]))<<32 | uint64(o.Uint32(b[148:]))
	}
	in.realtime = o.Uint16(b[90:])&1 != 0
	if in.size < 0 || in.size > 1<<54 || in.count > 1<<20 || in.realtime && (d.rtBlocks == 0 || in.mode != regular) {
		return inode{}, f.ErrRange
	}
	return in, nil
}
func (d *disk) inodeAt(ctx context.Context, n uint64) (inode, error) {
	pos, e := d.inodeOffset(n)
	if e != nil {
		return inode{}, e
	}
	b, e := d.read(ctx, pos, d.inodeSize)
	if e != nil {
		return inode{}, e
	}
	return d.diskInode(n, pos, b)
}

func (d *disk) diskInode(n uint64, pos int64, b []byte) (inode, error) {
	if int64(len(b)) != d.inodeSize || len(b) < 100 {
		return inode{}, f.ErrCorrupt
	}
	base := 176
	if d.v4 {
		base = 100
		if len(b) < base || u32(b, 96) != math.MaxUint32 {
			return inode{}, f.ErrCorrupt
		}
	} else if !checked(b, 100) {
		return inode{}, f.ErrCorrupt
	}
	in, e := d.decodeCore(b, n, be)
	if e != nil {
		return inode{}, e
	}
	end := len(b)
	if b[82] != 0 {
		end = base + int(b[82])*8
	}
	if end > len(b) {
		return inode{}, f.ErrCorrupt
	}
	in.body = b[base:end]
	if d.v4 {
		return d.v4Terminal(in)
	}
	in.forkBlocks = u64(b, 64)
	if b[82] != 0 && (in.mode == regular || d.parents && (in.mode == directory || in.mode == symbolicLink)) && in.links != 0 {
		in.attr = &attributeFork{start: pos + int64(end), format: b[83], count: in.attributeCount, raw: b[end:]}
	}
	return in, nil
}

type extent struct {
	logical, physical, length int64 // filesystem blocks
	unwritten                 bool
}

func (d *disk) extent(b []byte) (extent, error) { return d.dataExtent(b, false) }

func (d *disk) dataExtent(b []byte, realtime bool) (extent, error) {
	if len(b) < 16 {
		return extent{}, f.ErrCorrupt
	}
	a, z := u64(b, 0), u64(b, 8)
	off := int64(a>>9) & ((1 << 54) - 1)
	fsb := (a&511)<<43 | z>>21
	n := int64(z & 0x1fffff)
	if realtime {
		// Classic realtime data addresses are linear block numbers. Block
		// zero is usable. Metadata and the BMBT still live on the data member.
		block := int64(fsb)
		if d.rtUnit <= 0 || n <= 0 || off > math.MaxInt64/d.block-n || block > d.rtCount*d.rtUnit-n || block%d.rtUnit != off%d.rtUnit {
			return extent{}, f.ErrRange
		}
		return extent{off, block, n, a>>63 != 0}, nil
	}
	block, e := d.physical(fsb, n)
	if e != nil || off > math.MaxInt64/d.block-n || block == 0 || d.overlapsLog(block, n) {
		return extent{}, f.ErrRange
	}
	return extent{off, block, n, a>>63 != 0}, nil
}
func (d *disk) fork(ctx context.Context, in inode) ([]extent, error) {
	return d.forkAvoid(ctx, in, nil)
}

// A data fork pointer cannot claim an attribute page of the same inode.
func (d *disk) forkAvoid(ctx context.Context, in inode, occupied map[int64]bool) ([]extent, error) {
	var spans []extent
	add := func(b []byte, n int) error {
		if n > (len(b)/16) || uint64(len(spans)+n) > in.count {
			return f.ErrCorrupt
		}
		for i := 0; i < n; i++ {
			e, err := d.dataExtent(b[i*16:], in.realtime)
			if err != nil {
				return err
			}
			if k := len(spans); k > 0 && spans[k-1].logical+spans[k-1].length > e.logical {
				return f.ErrCorrupt
			}
			spans = append(spans, e)
		}
		return nil
	}
	switch in.format {
	case extents:
		if e := add(in.body, int(in.count)); e != nil {
			return nil, e
		}
	case btree:
		if len(in.body) < 20 {
			return nil, f.ErrCorrupt
		}
		level := int(u16(in.body, 0))
		if level < 1 || level > 10 {
			return nil, f.ErrCorrupt
		}
		guard := f.NewWalkGuard(65536)
		var walk func([]byte, int, int, int) error
		walk = func(b []byte, h, n, depth int) error {
			if n == 0 {
				return f.ErrCorrupt
			}
			b = b[h:]
			if depth == 0 {
				return add(b, n)
			}
			capacity := len(b) / 16
			if n > capacity {
				return f.ErrCorrupt
			}
			for j := 0; j < n; j++ {
				if j > 0 && u64(b, j*8) <= u64(b, (j-1)*8) {
					return f.ErrCorrupt
				}
				block, e := d.physical(u64(b, (j+capacity)*8), 1)
				if e != nil {
					return e
				}
				if occupied[block] {
					return f.ErrCorrupt
				}
				if e = guard.Visit(uint64(block)); e != nil {
					return e
				}
				group, local := &d.groups[block/d.agblocks], block%d.agblocks
				free, e := group.unused(local)
				if e != nil || free || !group.owners.ownsTree(in.number, local) {
					return f.ErrGap
				}
				child, e := d.read(ctx, block*d.block, d.block)
				if e != nil {
					return e
				}
				if string(child[:4]) != "BMA3" || int(u16(child, 4)) != depth-1 || u64(child, 24) != uint64(block*d.block/512) || !bytes.Equal(child[40:56], d.meta) || u64(child, 56) != in.number || !checked(child, 64) {
					return f.ErrCorrupt
				}
				if e = walk(child, 72, int(u16(child, 6)), depth-1); e != nil {
					return e
				}
			}
			return nil
		}
		if e := walk(in.body, 4, int(u16(in.body, 2)), level); e != nil {
			return nil, e
		}
	default:
		return nil, f.ErrCorrupt
	}
	if uint64(len(spans)) != in.count || in.realtime && !d.wholeRT(spans) {
		return nil, f.ErrCorrupt
	}
	return spans, nil
}

// split turns a contiguous extent into pieces at current allocation changes.
// A shared middle interval remains allocated and therefore cannot be offered
// as a recovered byte of the deleted object.
func (d *disk) mapping(ctx context.Context, in inode, deleted bool) ([]f.Run, error) {
	if in.size == 0 {
		return nil, nil
	}
	if deleted && in.format == btree {
		return nil, f.ErrGap
	}
	spans, e := d.fork(ctx, in)
	if e != nil {
		return nil, e
	}
	var out logicalRuns
	var cursor int64
	push := func(end, physical int64, state f.State, reason string) error {
		end = min(end, in.size)
		if end < cursor {
			return f.ErrCorrupt
		}
		if end == cursor {
			return nil
		}
		run := f.Run{Span: f.Span{Offset: cursor, Length: end - cursor}, State: state, Reason: reason}
		if state == f.Data {
			run.Physical = physical
			run.Member = d.m.ID
			if in.realtime {
				run.Member = d.rt.ID
			}
		}
		if e := out.add(ctx, run, in.mode == regular && !deleted); e != nil {
			return e
		}
		cursor = end
		return nil
	}
	for _, span := range spans {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		start := span.logical * d.block
		if start >= in.size {
			break
		}
		if e = push(start, 0, f.Zero, "sparse range"); e != nil {
			return nil, e
		}
		if span.unwritten && (!d.rmap || in.realtime) {
			if e = push(start+span.length*d.block, 0, f.Zero, "unwritten extent"); e != nil {
				return nil, e
			}
			continue
		}
		var base int64
		group := &d.rtSpace
		if !in.realtime {
			agno := span.physical / d.agblocks
			group = &d.groups[agno]
			base = agno * d.agblocks
		}
		first := span.physical - base
		if !group.spaceOK || deleted && group.refUnknown || (d.exchange || d.parents) && (group.mapUnknown || group.owners == nil || group.refUnknown || group.mapConflict || group.refConflict) {
			why := "allocation group state unavailable"
			if in.realtime {
				why = "XFS realtime member or allocation state unavailable"
			}
			if e = push(start+span.length*d.block, 0, f.Missing, why); e != nil {
				return nil, e
			}
			continue
		}
		at := first
		for at < first+span.length && cursor < in.size {
			i := sort.Search(len(group.extents), func(i int) bool { return group.extents[i].end > at })
			free := i < len(group.extents) && group.extents[i].first <= at
			stop := first + span.length
			if i < len(group.extents) {
				if free {
					stop = min(stop, group.extents[i].end)
				} else {
					stop = min(stop, group.extents[i].first)
				}
			}
			stop, system := group.boundary(at, stop)
			stop, agree := group.agreement(at, stop)
			ownerOK := true
			if agree && !system && free == deleted {
				stop, ownerOK = group.permits(in.number, deleted, span, first, at, stop)
			}
			if stop <= at {
				return nil, f.ErrCorrupt
			}
			next := start + (stop-first)*d.block
			if !agree {
				e = push(next, 0, f.Missing, "XFS reference count disagrees with reverse mappings")
			} else if system {
				e = push(next, 0, f.Missing, "reserved XFS allocation metadata")
			} else if !ownerOK {
				why := "XFS reverse mapping disagrees with requested owner or logical range"
				if deleted {
					why = "current reverse mapping claims an otherwise-free XFS range"
					if group.mapUnknown {
						why = "XFS reverse mapping unavailable for deleted range"
					}
				}
				e = push(next, 0, f.Missing, why)
			} else if free == deleted && span.unwritten {
				e = push(next, 0, f.Zero, "unwritten extent")
			} else if free == deleted {
				e = push(next, (base+at)*d.block, f.Data, "")
			} else {
				e = push(next, 0, f.Missing, "current allocation conflicts with requested version")
			}
			if e != nil {
				return nil, e
			}
			at = stop
		}
	}
	if e = push(in.size, 0, f.Zero, "sparse range"); e != nil {
		return nil, e
	}
	return out.finish(), nil
}
