package xfs

import (
	"bytes"
	"context"
	"math/bits"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	attrLeafHeader = 80
	remoteHeader   = 56
	attrBlockLimit = 8192
)

// No sharing is permitted for attributes. In the absence of an rmap
// tree, page identity must still be checked after this test.
func (d *disk) attrOwned(ino uint64, logical, physical int64) bool {
	return d.attrClaim(ino, logical, physical, false)
}

func (d *disk) attrClaim(ino uint64, logical, physical int64, tree bool) bool {
	id, local := physical/d.agblocks, physical%d.agblocks
	g := &d.groups[id]
	if !g.filesOK || !g.spaceOK || g.mapUnknown || g.refUnknown || d.parents && (g.mapConflict || g.refConflict) {
		return false
	}
	if free, e := g.unused(local); e != nil || free {
		return false
	}
	if !d.rmap {
		if _, system := g.boundary(local, local+1); system {
			return false
		}
		i := sort.Search(len(g.shared), func(i int) bool { return g.shared[i].end > local })
		return i == len(g.shared) || local < g.shared[i].first
	}
	if g.owners == nil {
		return false
	}
	v := g.owners.attributes
	i := sort.Search(len(v), func(i int) bool { return v[i].end > local })
	if i == len(v) {
		return false
	}
	r := v[i]
	if r.first > local || r.owner != ino || r.offset&attrMap == 0 || (r.offset&treeMap != 0) != tree {
		return false
	}
	if tree {
		return r.offset&ownerOffset == 0
	}
	return int64(r.offset&ownerOffset)+(local-r.first) == logical
}

// Keep the mapping separate from the object data fork. A missing
// authorization for a payload page preserves the gap at its offset.
func (d *disk) attrBlocks(ctx context.Context, in inode) (map[int64]int64, error) {
	a := in.attr
	if a == nil || a.count == 0 {
		return nil, f.ErrCorrupt
	}
	claimed := make(map[int64]bool)
	var mapping []extent
	var e error
	switch a.format {
	case extents:
		if uint64(a.count) > uint64(len(a.raw)/16) {
			return nil, f.ErrCorrupt
		}
		mapping, e = d.fork(ctx, inode{number: in.number, format: extents, count: uint64(a.count), body: a.raw})
	case btree:
		mapping, e = d.attrBmap(ctx, in, claimed)
	default:
		return nil, f.ErrCorrupt
	}
	if e != nil {
		return nil, e
	}
	physical := make([]int64, 0, len(claimed))
	for k := range claimed {
		physical = append(physical, k)
	}
	blocks := make(map[int64]int64)
	for _, r := range mapping {
		if r.unwritten || r.logical+r.length > 1<<32 {
			return nil, f.ErrCorrupt
		}
		if r.length > attrBlockLimit-int64(len(claimed)) {
			return nil, f.ErrGap
		}
		for i := int64(0); i < r.length; i++ {
			if i%512 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			at := r.physical + i
			if claimed[at] {
				return nil, f.ErrCorrupt
			}
			claimed[at] = true
			physical = append(physical, at)
			if !d.attrOwned(in.number, r.logical+i, at) {
				at = -1
			}
			blocks[r.logical+i] = at
		}
	}
	sort.Slice(physical, func(i, j int) bool { return physical[i] < physical[j] })
	// A short-form directory or symlink has no physical data extents. Directory
	// entries and parent are verified by dirEntries before traversal.
	if d.parents && (in.mode == directory || in.mode == symbolicLink) && in.format == local {
		if in.count != 0 || in.size < 0 || in.size > int64(len(in.body)) {
			return nil, f.ErrCorrupt
		}
		return blocks, nil
	}
	body, e := d.forkAvoid(ctx, in, claimed)
	if e != nil {
		return nil, e
	}
	for i, r := range body {
		if i%512 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		k := sort.Search(len(physical), func(k int) bool { return physical[k] >= r.physical })
		if k < len(physical) && physical[k] < r.physical+r.length {
			return nil, f.ErrCorrupt
		}
	}
	return blocks, nil
}

// XFS DA trees rotate the accumulated name key by seven bits per byte.
func attrNameKey(name []byte) uint32 {
	var h uint32
	for _, c := range name {
		h = bits.RotateLeft32(h, 7) ^ uint32(c)
	}
	return h
}

// Parent references never become user streams. Retain only a
// bounded copy, without pinning the leaf and unrelated values.
type parentAttribute struct {
	name  string
	value [12]byte
}

type attrEntry struct {
	userValue
	parent *parentAttribute
	remote int64
	user   bool
}

// Validate the entry array and all name, value and free-space regions,
// including those of other namespaces, before producing any streams.
func (d *disk) attrLeaf(b []byte, ino uint64, pos int64) ([]attrEntry, error) {
	return d.attrLeafPage(b, ino, pos, 0, 0, make(map[string]bool))
}

func (d *disk) attrLeafPage(b []byte, ino uint64, pos int64, next, prior uint32, seen map[string]bool) ([]attrEntry, error) {
	if len(b) < attrLeafHeader || int64(len(b)) != d.block || u32(b, 0) != next || u32(b, 4) != prior || u16(b, 8) != 0x3bee ||
		u16(b, 10) != 0 || !checked(b, 12) || u64(b, 16) != uint64(pos/512) || !bytes.Equal(b[32:48], d.meta) || u64(b, 48) != ino {
		return nil, f.ErrCorrupt
	}
	n, used, first := int(u16(b, 56)), int(u16(b, 58)), int(u16(b, 60))
	tableEnd := attrLeafHeader + 8*n
	if n == 0 || b[62] > 1 || first < tableEnd || first >= len(b) || first%4 != 0 || used > len(b)-first || b[62] == 0 && first+used != len(b) {
		return nil, f.ErrCorrupt
	}
	taken := make([]bool, len(b))
	claim := func(start, end int) bool {
		if start < tableEnd || end > len(b) || start >= end || start%4 != 0 || end%4 != 0 {
			return false
		}
		for j := start; j < end; j++ {
			if taken[j] {
				return false
			}
			taken[j] = true
		}
		return true
	}
	var boundary bool
	for i := 64; i < 76; i += 4 {
		base, size := int(u16(b, i)), int(u16(b, i+2))
		if size > 0 && base+size == first {
			boundary = true
		}
		if size > 0 && !claim(base, base+size) {
			return nil, f.ErrCorrupt
		}
	}
	// A packed leaf has one continuous free range. A fragmented
	// leaf may advertise only the three largest available holes.
	if b[62] == 0 {
		for i := tableEnd; i < first; i++ {
			if !taken[i] {
				return nil, f.ErrCorrupt
			}
		}
	}
	var prev uint32
	var out []attrEntry
	lowest, count := len(b), 0
	for i := attrLeafHeader; i < tableEnd; i += 8 {
		key, off, flags := u32(b, i), int(u16(b, i+4)), b[i+6]
		ns := flags &^ byte(1)
		if key < prev || off < first || off > len(b)-3 || b[i+7] != 0 || ns != 0 && ns != 2 && ns != 4 && ns != 8 {
			return nil, f.ErrCorrupt
		}
		prev = key
		lowest = min(lowest, off)
		ent := attrEntry{user: ns == 0}
		start := off + 3
		length := int(b[off+2])
		ent.size = int64(u16(b, off))
		padded := (3 + length + int(ent.size) + 3) &^ 3
		if flags&1 == 0 {
			if off > len(b)-9 {
				return nil, f.ErrCorrupt
			}
			ent.remote = int64(u32(b, off))
			ent.size = int64(u32(b, off+4))
			if ent.remote == 0 || ent.size <= 0 || ent.size > 65536 {
				return nil, f.ErrCorrupt
			}
			start = off + 9
			length = int(b[off+8])
			// Linux preserves two historical bytes of padding.
			padded = (11 + length + 3) &^ 3
		}
		if length == 0 || !claim(off, off+padded) {
			return nil, f.ErrCorrupt
		}
		count += padded
		name := b[start : start+length]
		id := string([]byte{ns}) + string(name)
		hash := attrNameKey(name)
		if ns == 8 && d.parents {
			if ent.remote != 0 || ent.size != 12 {
				return nil, f.ErrCorrupt
			}
			val := b[start+length : start+length+12]
			// Same component, different parents: the directory inode
			// participates in both lookup and uniqueness, not its generation.
			id += string(val[:8])
			hash ^= u32(val, 0) ^ u32(val, 4)
			ent.parent = &parentAttribute{name: string(name), value: [12]byte(val)}
		}
		if seen[id] || bytes.IndexByte(name, 0) >= 0 || hash != key {
			return nil, f.ErrCorrupt
		}
		seen[id] = true
		if ent.user {
			ent.name = userStream(name)
			ent.source = "V5 attribute leaf, CRC, owner, disk location, namespace, entry bounds and name key checked"
			if ent.remote == 0 && ent.size > 0 {
				ent.runs = []f.Run{{Span: f.Span{Length: ent.size}, State: f.Data, Member: d.m.ID, Physical: pos + int64(start+length)}}
			}
		}
		out = append(out, ent)
	}
	// A split may leave a hole below the lowest remaining value.
	// Only accept that older lower bound when a recorded free range
	// ends there. Never use it as the start of a value.
	if count != used || first != lowest && (b[62] == 0 || !boundary) {
		return nil, f.ErrCorrupt
	}
	return out, nil
}

func (d *disk) valueBlock(ctx context.Context, ino uint64, physical int64, w f.Span) (f.Run, error) {
	missing := f.Run{Span: w, State: f.Missing, Reason: "XFS remote attribute page missing or ownership unverified"}
	if physical < 0 {
		return missing, nil
	}
	pos := physical * d.block
	b, e := d.read(ctx, pos, d.block)
	if e != nil {
		if isolated(e) {
			return missing, nil
		}
		return f.Run{}, e
	}
	if len(b) < remoteHeader || string(b[:4]) != "XARM" || int64(u32(b, 4)) != w.Offset || int64(u32(b, 8)) != w.Length ||
		!checked(b, 12) || !bytes.Equal(b[16:32], d.meta) || u64(b, 32) != ino || u64(b, 40) != uint64(pos/512) || u64(b, 48) != ^uint64(0) {
		missing.Reason = "XFS remote attribute page identity, range or CRC mismatch"
		return missing, nil
	}
	return f.Run{Span: w, State: f.Data, Member: d.m.ID, Physical: pos + remoteHeader}, nil
}

func (d *disk) leafUser(ctx context.Context, in inode) ([]userValue, error) {
	return d.leafAttributes(ctx, in, nil, true)
}

// Validate the complete tree and collect parent pointers when needed.
// Inspect remote value blocks only in an explicit user attribute scan.
// Both outputs are usable only after the entire walk succeeds.
func (d *disk) leafAttributes(ctx context.Context, in inode, parents parentSet, readUser bool) ([]userValue, error) {
	blocks, e := d.attrBlocks(ctx, in)
	if e != nil {
		return nil, e
	}
	home, ok := blocks[0]
	if !ok || home < 0 {
		return nil, f.ErrGap
	}
	delete(blocks, 0)
	b, e := d.read(ctx, home*d.block, d.block)
	if e != nil {
		return nil, e
	}
	entries, e := d.attrTree(ctx, in.number, blocks, b, home*d.block)
	if e != nil {
		return nil, e
	}
	var out []userValue
	if readUser {
		out = make([]userValue, 0, len(entries))
	}
	payload := d.block - remoteHeader
	for _, v := range entries {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if parents != nil && v.parent != nil {
			if e := parents.add([]byte(v.parent.name), v.parent.value[:]); e != nil {
				return nil, e
			}
		}
		if v.remote != 0 {
			v.source += ", readable external payloads checked by block CRC, identity and logical range"
			for off := int64(0); off < v.size; off += payload {
				logical := v.remote + off/payload
				block, found := blocks[logical]
				if !found {
					return nil, f.ErrCorrupt
				}
				delete(blocks, logical)
				if !v.user || !readUser {
					continue
				}
				r, e := d.valueBlock(ctx, in.number, block, f.Span{Offset: off, Length: min(payload, v.size-off)})
				if e != nil {
					return nil, e
				}
				v.runs = append(v.runs, r)
			}
		}
		if v.user && readUser {
			if in.attr.format == btree {
				v.source += ", attribute extent tree CRC, owner, child keys and sibling bounds checked"
			}
			if d.rmap {
				v.source += ", reverse mapping required"
			} else {
				v.source += ", volume has no reverse mapping tree"
			}
			out = append(out, v.userValue)
		}
	}
	if len(blocks) != 0 {
		return nil, f.ErrCorrupt
	}
	return out, nil
}
