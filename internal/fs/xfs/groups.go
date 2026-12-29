package xfs

import (
	"bytes"
	"context"
	"math/bits"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type region struct{ first, end int64 }
type chunk struct {
	first uint32
	holes uint16
	free  uint64
}
type ag struct {
	shared                   []region
	pendingRefs              *[]refExtent
	mismatches               []shareMismatch
	refRoot                  agIndexRoot
	mapRoot                  agIndexRoot
	owners                   *ownerTable
	mapUnknown, mapConflict  bool
	refUnknown, refConflict  bool
	system                   []region
	flFirst, flLast, flCount int64
	extents                  []region
	inodes                   []chunk
	spaceOK                  bool
	filesOK                  bool
}

func (g *ag) unused(block int64) (bool, error) {
	if !g.spaceOK {
		return false, f.ErrGap
	}
	i := sort.Search(len(g.extents), func(i int) bool { return g.extents[i].end > block })
	free := i < len(g.extents) && g.extents[i].first <= block
	if _, ok := g.agreement(block, block+1); !ok {
		return false, f.ErrGap
	}
	if free && (g.refUnknown || g.mapUnknown) {
		return false, f.ErrGap
	}
	return free, nil
}
func (d *disk) header(ctx context.Context, index int64, space bool) ([]byte, error) {
	magic, sector, uuid, crc := "XAGI", int64(2), 296, 312
	if space {
		magic, sector, uuid, crc = "XAGF", 1, 64, 216
	}
	b, e := d.read(ctx, index*d.agblocks*d.block+sector*d.sector, d.sector)
	if e != nil {
		return nil, e
	}
	if string(b[:4]) != magic || u32(b, 4) != 1 || int64(u32(b, 8)) != index || int64(u32(b, 12)) != d.agSize(index) {
		return nil, f.ErrCorrupt
	}
	if d.v4 {
		if !v4AGHeader(b, space) {
			return nil, f.ErrCorrupt
		}
	} else if !bytes.Equal(b[uuid:uuid+16], d.meta) || !checked(b, crc) {
		return nil, f.ErrCorrupt
	}
	return b, nil
}
func (d *disk) tree(ctx context.Context, index int64, space bool) error {
	hdr, e := d.header(ctx, index, space)
	if e != nil {
		return e
	}
	root, levels := u32(hdr, 20), u32(hdr, 24)
	magic := "IAB3"
	leaf, key := 16, 4
	if space {
		root, levels = u32(hdr, 16), u32(hdr, 28)
		magic = "AB3B"
		leaf, key = 8, 8
	}
	head := 56
	if d.v4 {
		head = 16
		magic = "IABT"
		if space {
			magic = "ABTB"
		}
	}
	if levels == 0 || levels > 12 {
		return f.ErrCorrupt
	}
	guard := f.NewWalkGuard(1 << 17)
	a := &d.groups[index]
	// The count tree, reverse mappings, reference counts and free-inode
	// indexes have independent roots even when we do not descend them.
	if space {
		if d.rmap {
			a.mapRoot = agIndexRoot{block: u32(hdr, 24), levels: u32(hdr, 36), pages: u32(hdr, 80)}
		}
		if d.reflink {
			a.refRoot = agIndexRoot{block: u32(hdr, 88), levels: u32(hdr, 92), pages: u32(hdr, 84)}
		}
		a.flFirst, a.flLast, a.flCount = int64(u32(hdr, 40)), int64(u32(hdr, 44)), int64(u32(hdr, 48))
		for _, pos := range [][2]int{{16, 28}, {20, 32}, {24, 36}, {88, 92}} {
			if u32(hdr, pos[1]) != 0 {
				a.noteTree(int64(u32(hdr, pos[0])))
			}
		}
	} else {
		a.noteTree(int64(root))
		if u32(hdr, 332) != 0 {
			a.noteTree(int64(u32(hdr, 328)))
		}
	}
	total, free := int64(0), int64(0)
	var walk func(uint32, int) error
	walk = func(block uint32, level int) error {
		if block == 0 || int64(block) >= d.agSize(index) {
			return f.ErrRange
		}
		if e := guard.Visit(uint64(block)); e != nil {
			return e
		}
		pos := (index*d.agblocks + int64(block)) * d.block
		b, e := d.read(ctx, pos, d.block)
		if e != nil {
			return e
		}
		if string(b[:4]) != magic || int(u16(b, 4)) != level {
			return f.ErrCorrupt
		}
		if d.v4 {
			if level != 0 || u64(b, 8) != ^uint64(0) {
				return f.ErrCorrupt
			}
		} else if u64(b, 16) != uint64(pos/512) || !bytes.Equal(b[32:48], d.meta) || int64(u32(b, 48)) != index || !checked(b, 52) {
			return f.ErrCorrupt
		}
		if level != int(levels)-1 {
			a.noteTree(int64(block))
		}
		count := int(u16(b, 6))
		if level != 0 {
			capacity := (len(b) - 56) / (key + 4)
			if count == 0 || count > capacity {
				return f.ErrCorrupt
			}
			for i := 0; i < count; i++ {
				if i > 0 && u32(b, 56+i*key) <= u32(b, 56+(i-1)*key) {
					return f.ErrCorrupt
				}
				if e = walk(u32(b, 56+capacity*key+i*4), level-1); e != nil {
					return e
				}
			}
			return nil
		}
		if count > (len(b)-head)/leaf {
			return f.ErrCorrupt
		}
		for j := 0; j < count; j++ {
			at := head + j*leaf
			first := u32(b, at)
			if space {
				n := int64(u32(b, at+4))
				start := int64(first)
				if n == 0 || start < 1 || n > d.agSize(index)-start {
					return f.ErrCorrupt
				}
				if k := len(a.extents); k > 0 && start < a.extents[k-1].end {
					return f.ErrCorrupt
				}
				a.extents = append(a.extents, region{start, start + n})
				total += n
				if len(a.extents) > 1<<20 {
					return f.ErrBudget
				}
				continue
			}
			if !d.chunkStart(first) || int64(first)+64 > d.agSize(index)*d.inopb {
				return f.ErrCorrupt
			}
			if k := len(a.inodes); k > 0 && int64(first) < int64(a.inodes[k-1].first)+64 {
				return f.ErrCorrupt
			}
			row := chunk{first: first, free: u64(b, at+8)}
			available := uint64(0xffffffffffffffff)
			count, unused := 64, int(u32(b, at+4))
			if d.sparse {
				row.holes = u16(b, at+4)
				count = int(b[at+6])
				unused = int(b[at+7])
				for h := 0; h < 16; h++ {
					if row.holes&(1<<h) != 0 {
						available &^= uint64(15) << (4 * h)
					}
				}
			}
			if count != bits.OnesCount64(available) || unused != bits.OnesCount64(available&row.free) {
				return f.ErrCorrupt
			}
			total += int64(count)
			free += int64(unused)
			a.inodes = append(a.inodes, row)
			if len(a.inodes) > 1<<18 {
				return f.ErrBudget
			}
		}
		return nil
	}
	if e = walk(root, int(levels)-1); e != nil {
		return e
	}
	if space {
		if total != int64(u32(hdr, 52)) {
			return f.ErrCorrupt
		}
		if d.v4 {
			if e = d.v4Count(ctx, index, hdr, a); e != nil {
				return e
			}
		}
		a.spaceOK = true
	} else {
		if total != int64(u32(hdr, 16)) || free != int64(u32(hdr, 28)) {
			return f.ErrCorrupt
		}
		a.filesOK = true
	}
	return nil
}

// Only sparse-capable filesystems require alignment to a whole chunk.
// With dense allocation an inode cluster may start between multiples
// of 64. Records within the same block may also span several chunks.
func (g geometry) chunkStart(first uint32) bool {
	if g.inopb < 1 {
		return false
	}
	if first%64 == 0 {
		return true
	}
	if g.sparse || g.inopb >= 64 || int64(first)%g.inopb != 0 {
		return false
	}
	return g.inoalign == 0 || int64(first)/g.inopb%g.inoalign == 0
}
