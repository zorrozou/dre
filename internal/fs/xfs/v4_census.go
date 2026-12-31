package xfs

import (
	"context"
	"fmt"
	"math"
	"math/bits"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type v4OwnerRun struct {
	region
	reserved bool
}

// On a V4 data device an inode may point into a different AG. A missing
// inode tree, even far from the subject of a query, precludes a complete
// cross-check. Keep this opt-in pass separate from local free indexes.
type v4Census struct {
	observe                         func(uint64, []byte, *v4DirMap) error
	mapping                         *v4DirMap
	d                               *disk
	claims                          [][]v4OwnerRun
	n                               int
	slots, available, blocks, pages int64
	rbm, rsum                       uint64
}

// Reject collisions with independently known space before following a
// pointer. Collisions between file forks are checked after the census.
func (a *v4Census) add(block, length int64, reserved bool) error {
	d := a.d
	if block <= 0 || length <= 0 || block > d.blocks-length || d.agblocks < 1 {
		return f.ErrRange
	}
	group, at := block/d.agblocks, block%d.agblocks
	if at > d.agSize(group)-length {
		return f.ErrRange
	}
	g := &d.groups[group]
	if !g.spaceOK || !g.filesOK {
		return f.ErrGap
	}
	end := at + length
	if n, system := g.boundary(at, end); system || n != end {
		return f.ErrCorrupt
	}
	if n, free := regionBoundary(g.extents, at, end); free || n != end {
		return f.ErrCorrupt
	}
	if a.n >= 1<<22 {
		return f.ErrBudget
	}
	a.n++
	a.blocks += length
	a.claims[group] = append(a.claims[group], v4OwnerRun{region{at, end}, reserved})
	return nil
}

func (a *v4Census) slot(ctx context.Context, n uint64, b []byte, free bool) error {
	a.mapping = nil
	if len(b) < 100 || u16(b, 0) != 0x494e || b[4] != 2 || u32(b, 96) != math.MaxUint32 {
		return f.ErrCorrupt
	}
	size, blocks, count := u64(b, 56), u64(b, 64), u32(b, 76)
	mode, format, links := u16(b, 2)&0xf000, b[5], u32(b, 16)
	if free {
		if u16(b, 2) != 0 || links != 0 || size != 0 || blocks != 0 || count != 0 || u16(b, 80) != 0 || format != 0 && format != extents {
			return f.ErrCorrupt
		}
		return nil
	}
	if links == 0 || size > 1<<54 || count > 1<<20 || blocks > uint64(a.d.blocks) || u16(b, 90)&1 != 0 || u16(b, 80) != 0 {
		return f.ErrCorrupt
	}
	end := len(b)
	if b[82] != 0 {
		end = 100 + int(b[82])*8
		// Only an empty extent list in an allocated attribute fork.
		if end >= len(b) || b[83] != extents {
			return f.ErrCorrupt
		}
	}
	body := b[100:end]
	// The two inactive internal files are deliberately not treated as ordinary files.
	if n == a.rbm || n == a.rsum {
		if mode != regular || format != extents || links != 1 || size != 0 || count != 0 || blocks != 0 {
			return f.ErrCorrupt
		}
		return nil
	}
	if n == a.d.root && mode != directory {
		return f.ErrCorrupt
	}
	if mode != directory && mode != regular && mode != symbolicLink {
		return f.ErrCorrupt
	}
	if mode != regular && size == 0 {
		return f.ErrCorrupt
	}
	if format == local {
		if mode == regular || count != 0 || blocks != 0 || size > uint64(len(body)) {
			return f.ErrCorrupt
		}
		return nil
	}
	var used int64
	reserved := mode != regular
	switch format {
	case extents:
		if int(count) > len(body)/16 || reserved && count == 0 {
			return f.ErrCorrupt
		}
		var lastEnd int64
		for i := 0; i < int(count); i++ {
			x, e := a.d.extent(body[i*16:])
			if e != nil {
				return e
			}
			if x.logical < lastEnd || reserved && x.unwritten {
				return f.ErrCorrupt
			}
			if e = a.add(x.physical, x.length, reserved); e != nil {
				return e
			}
			lastEnd = x.logical + x.length
			used += x.length
		}
	case btree:
		if a.observe != nil && mode == directory && count >= 2 && count <= v4DirectoryExtents && (count <= 257 || a.d.block >= 4096) {
			a.mapping = &v4DirMap{records: make([]byte, 0, int(count)*16)}
		}
		var e error
		used, e = a.tree(ctx, body, count, reserved)
		if e != nil {
			return e
		}
	default:
		return f.ErrCorrupt
	}
	if uint64(used) != blocks {
		return f.ErrCorrupt
	}
	return nil
}

func (a *v4Census) scan(ctx context.Context) (string, error) {
	d := a.d
	var fd int64
	for id := int64(0); id < d.ags; id++ {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		g := &d.groups[id]
		if !g.filesOK || !g.spaceOK || !d.remaining[id] {
			return fmt.Sprintf("AG %d metadata is incomplete", id), f.ErrGap
		}
		fd += g.flCount + int64(g.v4Reclaim)
		for _, r := range g.extents {
			fd += r.end - r.first
		}
		a.slots += 64 * int64(len(g.inodes))
		if a.slots > 1<<24 {
			return "", f.ErrBudget
		}
		for _, ch := range g.inodes {
			a.available += int64(bits.OnesCount64(ch.free))
		}
	}
	b := d.v4OwnerSB
	if u64(b, 128) != uint64(a.slots) || u64(b, 136) != uint64(a.available) || u64(b, 144) != uint64(fd) {
		return "primary and group counters disagree", f.ErrCorrupt
	}
	if !d.allocated(d.root) || !d.allocated(a.rbm) || !d.allocated(a.rsum) {
		return "missing root or internal file allocation", f.ErrCorrupt
	}
	for id := int64(0); id < d.ags; id++ {
		for _, ch := range d.groups[id].inodes {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			first := uint64(id)<<(d.agbits+d.inobits) | uint64(ch.first)
			pos, e := d.inodeOffset(first)
			if e != nil {
				return "invalid inode chunk", e
			}
			raw, e := d.read(ctx, pos, 64*d.inodeSize)
			if e != nil {
				return fmt.Sprintf("AG %d inode chunk unavailable", id), e
			}
			for j := 0; j < 64; j++ {
				start := int64(j) * d.inodeSize
				n := first + uint64(j)
				record := raw[start : start+d.inodeSize]
				if e = a.slot(ctx, n, record, ch.free&(1<<j) != 0); e != nil {
					return fmt.Sprintf("AG %d inode %d has unavailable, contradictory or unsupported ownership", id, n), e
				}
				if a.observe != nil && u16(record, 2)&0xf000 == directory {
					if err := a.observe(n, record, a.mapping); err != nil {
						return "directory observation limit", err
					}
				}
			}
		}
	}
	return a.balance(ctx)
}

// Require a partition of each AG into fixed metadata, paired free records
// and disjoint inode claims. Never accept matching totals on their own.
// Publish reservations only after every group has balanced.
func (a *v4Census) balance(ctx context.Context) (string, error) {
	d := a.d
	// A displaced mapping leaves a gap in one AG and an overlap in
	// another. Prefer the precise overlap even when the gap comes first.
	missing := ""
	for i, rows := range a.claims {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		g := &d.groups[i]
		sort.Slice(rows, func(j, k int) bool { return rows[j].first < rows[k].first })
		var total, end int64
		for j, r := range rows {
			if j%4096 == 0 {
				if e := ctx.Err(); e != nil {
					return "", e
				}
			}
			if r.first < end {
				return fmt.Sprintf("AG %d has duplicate or overlapping ownership at block %d", i, r.first), f.ErrCorrupt
			}
			total += r.end - r.first
			end = r.end
		}
		for _, rr := range [][]region{g.system, g.extents} {
			for _, r := range rr {
				total += r.end - r.first
			}
		}
		if total != d.agSize(int64(i)) && missing == "" {
			missing = fmt.Sprintf("AG %d has unaccounted blocks", i)
		}
	}
	if missing != "" {
		return missing, f.ErrCorrupt
	}
	for i, rows := range a.claims {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		g := &d.groups[i]
		before := len(g.system)
		for _, r := range rows {
			if r.reserved {
				g.system = append(g.system, r.region)
			}
		}
		if len(g.system) > before {
			g.normalize()
		}
	}
	return fmt.Sprintf("%d live slots, %d mapped blocks including %d BMAP pages, checked all %d AGs", a.slots-a.available, a.blocks, a.pages, d.ags), ctx.Err()
}

func (d *disk) checkV4Owners(ctx context.Context) (string, error) {
	return d.visitV4Owners(ctx, nil)
}
func (d *disk) visitV4Owners(ctx context.Context, observe func(uint64, []byte, *v4DirMap) error) (string, error) {
	b := d.v4OwnerSB
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !d.v4 || !d.v4Lazy || int64(len(d.groups)) != d.ags || int64(len(d.remaining)) != d.ags || len(b) < 256 || d.external || d.rtBlocks != 0 {
		return "requires a complete V4 data device with lazy counters", f.ErrCorrupt
	}
	a := v4Census{d: d, observe: observe, claims: make([][]v4OwnerRun, d.ags), rbm: u64(b, 64), rsum: u64(b, 72)}
	if u64(b, 56) != d.root || a.rbm == a.rsum || a.rbm == d.root || a.rsum == d.root || u16(b, 176) != 0 {
		return "ambiguous root or internal inode identity", f.ErrCorrupt
	}
	for _, off := range []int{160, 168} {
		if q := u64(b, off); q != 0 && q != math.MaxUint64 {
			return "quota files not supported by this ownership pass", f.ErrCorrupt
		}
	}
	return a.scan(ctx)
}
