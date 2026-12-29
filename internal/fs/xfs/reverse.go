package xfs

import (
	"context"
	"fmt"
	"sort"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

const (
	attrMap         uint64 = 1 << 63
	treeMap         uint64 = 1 << 62
	unwrittenMap    uint64 = 1 << 61
	ownerOffset     uint64 = 1<<54 - 1
	staticOwner     uint64 = ^uint64(2)
	logOwner        uint64 = ^uint64(3)
	spaceOwner      uint64 = ^uint64(4)
	inodeTreeOwner  uint64 = ^uint64(5)
	inodeChunkOwner uint64 = ^uint64(6)
	refTreeOwner    uint64 = ^uint64(7)
	stagingOwner    uint64 = ^uint64(8)
)

type reverseKey struct {
	block         uint32
	owner, offset uint64
}

func (k reverseKey) less(b reverseKey) bool {
	if k.block != b.block {
		return k.block < b.block
	}
	if k.owner != b.owner {
		return k.owner < b.owner
	}
	return k.offset < b.offset
}
func diskKey(b []byte) reverseKey {
	return reverseKey{u32(b, 0), u64(b, 4), u64(b, 12) &^ unwrittenMap}
}

type reverseExtent struct {
	region
	owner, offset uint64
}

func (r reverseExtent) data() bool {
	return r.owner < 1<<63 && r.offset&(attrMap|treeMap|unwrittenMap) == 0
}
func (r reverseExtent) bounds() (reverseKey, reverseKey) {
	low := reverseKey{uint32(r.first), r.owner, r.offset &^ unwrittenMap}
	high := low
	high.block = uint32(r.end - 1)
	if r.owner < 1<<63 && r.offset&treeMap == 0 {
		high.offset += uint64(r.end - r.first - 1)
	}
	return low, high
}

func (d *disk) reverseRecord(id int64, b []byte) (reverseExtent, error) {
	first, n := int64(u32(b, 0)), int64(u32(b, 4))
	r := reverseExtent{region{first, first + n}, u64(b, 8), u64(b, 16)}
	head := (4*d.sector + d.block - 1) / d.block
	if n == 0 || r.end > d.agSize(id) || r.owner == 0 {
		return r, f.ErrCorrupt
	}
	if r.owner >= 1<<63 {
		if r.owner > staticOwner || r.owner < stagingOwner || r.offset != 0 {
			return r, f.ErrCorrupt
		}
		if r.owner == staticOwner {
			if first != 0 || n != head {
				return r, f.ErrCorrupt
			}
			return r, nil
		}
		if r.owner == logOwner {
			if d.external || id*d.agblocks+first != d.logstart || n != d.logblocks {
				return r, f.ErrCorrupt
			}
			return r, nil
		}
		if !d.reflink && (r.owner == refTreeOwner || r.owner == stagingOwner) {
			return r, f.ErrCorrupt
		}
	} else {
		off := r.offset & ownerOffset
		if r.offset&^(attrMap|treeMap|unwrittenMap|ownerOffset) != 0 || r.offset&treeMap != 0 && off != 0 ||
			r.offset&unwrittenMap != 0 && r.offset&(treeMap|attrMap) != 0 || uint64(n-1) > ownerOffset-off {
			return r, f.ErrCorrupt
		}
		pos, e := d.inodeOffset(r.owner)
		if e != nil || pos/d.block%d.agblocks < head {
			return r, f.ErrCorrupt
		}
	}
	if first < head || d.overlapsLog(id*d.agblocks+first, n) {
		return r, f.ErrCorrupt
	}
	return r, nil
}

// Unlike the free-space tree, multiple leaves may cover the same
// physical blocks. A parent's high key is its greatest inclusive end
// key over all descendants, not necessarily that of the last record.
func (d *disk) reverseMap(ctx context.Context, id int64) ([]reverseExtent, []region, error) {
	if !d.rmap {
		return nil, nil, nil
	}
	g := &d.groups[id]
	tree := agIndex{d: d, id: id, root: g.mapRoot, magic: "RMB3"}
	var out []reverseExtent
	var last reverseKey
	var maxEnd, exclusive int64
	var hasLog bool
	var walk func(uint32, int) (reverseKey, reverseKey, error)
	walk = func(block uint32, level int) (low reverseKey, high reverseKey, err error) {
		b, e := tree.page(ctx, block, level)
		if e != nil {
			return low, high, e
		}
		n := int(u16(b, 6))
		cap := (len(b) - 56) / 44
		if n < 1 || level == 0 && n > (len(b)-56)/24 || level > 0 && n > cap {
			return low, high, f.ErrCorrupt
		}
		for i := 0; i < n; i++ {
			var lo, hi reverseKey
			if level == 0 {
				if len(out) >= 1<<18 {
					return low, high, f.ErrBudget
				}
				r, e := d.reverseRecord(id, b[56+i*24:])
				if e != nil {
					return low, high, e
				}
				lo, hi = r.bounds()
				if r.owner == logOwner {
					hasLog = true
				}
				if len(out) == 0 && r.owner != staticOwner || len(out) > 0 && !last.less(lo) {
					return low, high, f.ErrCorrupt
				}
				if !r.data() || !d.reflink {
					if r.first < maxEnd {
						return low, high, f.ErrCorrupt
					}
					exclusive = r.end
				} else if r.first < exclusive {
					return low, high, f.ErrCorrupt
				}
				maxEnd = max(maxEnd, r.end)
				last = lo
				out = append(out, r)
			} else {
				child := u32(b, 56+40*cap+4*i)
				lo, hi, e = walk(child, level-1)
				if e != nil {
					return low, high, e
				}
				if diskKey(b[56+40*i:]) != lo || diskKey(b[76+40*i:]) != hi {
					return low, high, f.ErrCorrupt
				}
			}
			if i == 0 {
				low = lo
			}
			if i == 0 || high.less(hi) {
				high = hi
			}
		}
		return low, high, nil
	}
	if _, _, e := walk(tree.root.block, int(tree.root.levels)-1); e != nil {
		return nil, tree.pages, e
	}
	if !d.external && d.logblocks > 0 && d.logstart/d.agblocks == id && !hasLog {
		return nil, tree.pages, f.ErrCorrupt
	}
	if !tree.complete() {
		return nil, tree.pages, f.ErrCorrupt
	}
	for j, page := range tree.pages {
		if j%512 == 0 {
			if e := ctx.Err(); e != nil {
				return nil, tree.pages, e
			}
		}
		i := sort.Search(len(out), func(i int) bool { return out[i].first > page.first }) - 1
		if i < 0 || out[i].owner != spaceOwner || out[i].end < page.end {
			return nil, tree.pages, f.ErrCorrupt
		}
	}
	if e := logicalOwners(ctx, out); e != nil {
		return nil, tree.pages, e
	}
	return out, tree.pages, nil
}

// Different file offsets can share storage. Within this AG, a single
// offset of a given fork may only point to one place. Tree blocks have
// no file offset. Unwritten extents do participate in the check.
func logicalOwners(ctx context.Context, rows []reverseExtent) error {
	var files []reverseExtent
	for i, r := range rows {
		if i%512 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		if r.owner < 1<<63 && r.offset&treeMap == 0 {
			files = append(files, r)
		}
	}
	sort.Slice(files, func(i, j int) bool {
		a, b := files[i], files[j]
		if a.owner != b.owner {
			return a.owner < b.owner
		}
		return a.offset&^unwrittenMap < b.offset&^unwrittenMap
	})
	for i := 1; i < len(files); i++ {
		if i%512 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		a, b := files[i-1], files[i]
		if a.owner == b.owner && a.offset&attrMap == b.offset&attrMap && (a.offset&ownerOffset)+uint64(a.end-a.first) > b.offset&ownerOffset {
			return f.ErrCorrupt
		}
	}
	return ctx.Err()
}

func (r reverseExtent) label() (string, string) {
	switch r.owner {
	case staticOwner:
		return "headers", ""
	case logOwner:
		return "internal log", ""
	case spaceOwner:
		return "allocation metadata", ""
	case inodeTreeOwner:
		return "inode tree", ""
	case inodeChunkOwner:
		return "inode chunk", ""
	case refTreeOwner:
		return "reference count tree", ""
	case stagingOwner:
		return "CoW staging", ""
	}
	what := "data"
	if r.offset&attrMap != 0 {
		what = "attribute"
	}
	if r.offset&treeMap != 0 {
		what += " extent tree"
	} else if r.offset&unwrittenMap != 0 {
		what = "unwritten"
	}
	return fmt.Sprintf("%s at physical block %d logical block %d", what, r.first, r.offset&ownerOffset), "inode/" + strconv.FormatUint(r.owner, 10)
}

func (d *disk) reportReverse(ctx context.Context, id int64, q u.Query, w f.Span, emit func(u.Observation) error) error {
	if !d.rmap {
		return nil
	}
	d.groups[id].normalize()
	rows, _, e := d.reverseMap(ctx, id)
	if e != nil {
		if !isolated(e) {
			return e
		}
		return emit(u.Observation{Span: w, Kind: u.Unknown, Source: fmt.Sprintf("XFS AG %d reverse mapping tree unavailable", id)})
	}
	if e = d.groups[id].compareRefs(ctx, rows); e != nil {
		return e
	}
	if e = d.reportMismatches(ctx, id, q, emit); e != nil {
		return e
	}
	for _, r := range rows {
		if e = ctx.Err(); e != nil {
			return e
		}
		start := (id*d.agblocks + r.first) * d.block
		if start >= w.End() {
			break
		}
		part, ok := q.Clip(f.Span{Offset: start, Length: (r.end - r.first) * d.block})
		if !ok {
			continue
		}
		what, owner := r.label()
		if e = emit(u.Observation{Span: part, Kind: u.Used, Owner: owner, Source: fmt.Sprintf("XFS AG %d reverse map %s", id, what), Confirmed: true}); e != nil {
			return e
		}
	}
	return nil
}
