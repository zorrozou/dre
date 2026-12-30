package ext4

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const maxIndexBlocks = f.MaxDirectoryIndexBlocks
const maxIndexRows = 32768

// A complete view can rule out a move to a different leaf. Keep full rows
// only. Deleted names left in leaf padding are not part of this comparison.
type indexNames struct {
	ids         map[uint32]byte
	names       map[string]uint32
	directories uint16
}

func newIndexNames() *indexNames {
	return &indexNames{ids: map[uint32]byte{}, names: map[string]uint32{}}
}

func (l *directoryLog) indexRows(b []byte, dir inode, up uint32, set *indexNames) ([]committedName, error) {
	if !checkedLeaf(b, dir.seed) {
		return nil, f.ErrCorrupt
	}
	body := b[:len(b)-12]
	if e := l.rows(body, -1); e != nil {
		return nil, e
	}
	var result []committedName
	for at := 0; at < len(body); {
		no, n, name, _ := l.d.entry(body[at:])
		if no != 0 {
			if len(set.names) >= maxIndexRows {
				return nil, f.ErrGap
			}
			kind := body[at+7]
			if no == dir.num || no == up || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") || set.names[name] != 0 || kind == 0 {
				return nil, f.ErrCorrupt
			}
			if old, ok := set.ids[no]; ok && (kind == 2 || kind != old) {
				return nil, f.ErrCorrupt
			}
			set.names[name] = no
			set.ids[no] = kind
			if kind == 2 {
				set.directories++
				result = append(result, committedName{no, at, name})
			}
		}
		at += n
	}
	return result, nil
}

// Check a complete directory, including routing pages, in extent order.
// All three transaction orders are fixed for this one call. Reuse only
// their checked block maps for the same group, never an individual bit,
// a parent identity or a revocation result.
func (l *directoryLog) indexAllocation(blocks []int64, slots [3]int) error {
	d := l.d
	var last indexGroup
	read := func(group int64, step int) ([]byte, error) {
		order := l.reader.h.stamp(slots[step]).Order
		return l.reader.allocationBitmap(l.ctx, group, order, false, false)
	}
	for _, block := range blocks {
		if e := l.ctx.Err(); e != nil {
			return e
		}
		used, e := d.blockUsed(l.ctx, block)
		if e != nil {
			return e
		}
		if !used || block < d.first || l.reader.h.blocked(uint64(block), slots[2]) {
			return f.ErrGap
		}
		bit := block - d.first
		if e = last.check(bit/d.bpg, bit%d.bpg, read); e != nil {
			return e
		}
	}
	return nil
}

type indexGroup struct {
	group int64
	maps  [3][]byte
}

func (g *indexGroup) check(group, index int64, read func(int64, int) ([]byte, error)) error {
	if group < 0 || index < 0 {
		return f.ErrCorrupt
	}
	if g.group != group || g.maps[0] == nil {
		var fresh indexGroup
		fresh.group = group
		for i := range fresh.maps {
			bits, e := read(group, i)
			if e != nil {
				return e
			}
			fresh.maps[i] = bits
		}
		*g = fresh
	}
	for _, bits := range g.maps {
		if index/8 >= int64(len(bits)) || bits[index/8]&(1<<uint(index%8)) == 0 {
			return f.ErrCorrupt
		}
	}
	return nil
}

// mapsRoot has already checked the number, order, length, bounds and
// disjointness of every written direct extent.
func (l *directoryLog) indexBlocks(in inode, root int64) ([]int64, error) {
	if in.flags&0x1000 == 0 || in.size <= l.d.block || in.size%l.d.block != 0 || in.size/l.d.block > maxIndexBlocks || !l.mapsRoot(in, uint64(root)) {
		return nil, f.ErrGap
	}
	var blocks []int64
	for i := 0; i < int(u16(in.bytes, 42)); i++ {
		base := 52 + 12*i
		start := int64(u16(in.bytes, base+6))<<32 | int64(u32(in.bytes, base+8))
		for j := int64(0); j < int64(u16(in.bytes, base+4)); j++ {
			blocks = append(blocks, start+j)
		}
	}
	return blocks, nil
}

type indexPair struct {
	home      int
	old, next parentVersion
	proof     f.DirectoryIndexProof
}

func (l *directoryLog) snapshotPage(block int64, base uint64, at int, in inode) (parentVersion, error) {
	rank := l.reader.h.stamp(at).Order
	b, pos, r, e := l.reader.page(l.ctx, uint64(block), rank)
	if e != nil {
		return parentVersion{}, e
	}
	if r.Order < base || r.Order > rank || r.Value.Escaped {
		return parentVersion{}, f.ErrGap
	}
	return parentVersion{int(l.reader.h.stamp(0).Order - r.Order), pos, r.Value.LogBlock, b, in, nil}, nil
}

// Take the last three non-empty commits of a validated JBD2 chain.
// The ring reader already checks checksums, sequence numbers and physical
// adjacency on both sides of an empty transaction. Never jump over a
// descriptor or a revoke record, including a zero-entry revoke block.
func indexCommits(tx []jbd2.Transaction) ([3]int, bool) {
	var slots [3]int
	n := 0
	for i, t := range tx {
		if i-n > 16 || t.LogBlocks == 0 || i > 0 && t.Sequence+1 != tx[i-1].Sequence {
			return slots, false
		}
		if t.LogBlocks == 1 {
			if t.Start == 0 || t.Start != t.Commit || len(t.Blocks) != 0 || len(t.Revoked) != 0 {
				return slots, false
			}
			continue
		}
		if t.Start == 0 || t.Commit == 0 || t.Start == t.Commit || len(t.Blocks) == 0 {
			return slots, false
		}
		slots[n] = i
		n++
		if n == len(slots) {
			return slots, true
		}
	}
	return slots, false
}

// Require a complete layout and a matching deletion pair. Each leaf,
// including an unchanged one, needs a journal witness in this window.
// Never substitute home bytes for a missing journal page.
func (l *directoryLog) indexHistory(root int, want map[uint32]int, pages map[int64]int) error {
	d, h := l.d, l.reader.h
	tx := h.index.Transactions
	slots, ok := indexCommits(tx)
	if !ok {
		return f.ErrGap
	}
	p := l.report.Pages[root]
	n, err := strconv.ParseUint(p.Owner, 10, 32)
	if err != nil {
		return f.ErrCorrupt
	}
	up, err := strconv.ParseUint(p.Parent, 10, 32)
	if err != nil {
		return f.ErrCorrupt
	}
	now, used, e := l.inode(uint32(n))
	if e != nil {
		return e
	}
	if !used || now.kind != modeDir || inodeText(now.gen) != p.Generation {
		return f.ErrCorrupt
	}
	blocks, e := l.indexBlocks(now, p.Offset/d.block)
	if e != nil {
		return e
	}
	base := h.stamp(slots[2]).Order
	var records [3]inode
	for i := range records {
		v, e := l.record(now.num, h.stamp(slots[i]).Order, false)
		if e != nil {
			return e
		}
		if !identity(now).matches(v) || v.flags != now.flags || v.size != now.size || !bytes.Equal(v.bytes[40:100], now.bytes[40:100]) {
			return f.ErrCorrupt
		}
		records[i] = v
	}
	if !bytes.Equal(now.bytes, records[0].bytes) {
		return f.ErrCorrupt
	}

	if e = l.indexAllocation(blocks, slots); e != nil {
		return e
	}
	var proof f.DirectoryIndexProof
	var routes []uint32
	var pairs []indexPair
	before, after := newIndexNames(), newIndexNames()
	for logical, block := range blocks {
		if e = l.ctx.Err(); e != nil {
			return e
		}
		if logical > 0 && routes[logical] == uint32(logical) {
			continue
		}
		home, ok := pages[block]
		if !ok {
			return f.ErrGap
		}
		page := l.report.Pages[home]
		if page.Owner != p.Owner || page.Generation != p.Generation || logical == 0 && root != home || logical > 0 && page.Kind != "leaf" {
			return f.ErrCorrupt
		}
		old, e := l.snapshotPage(block, base, slots[1], records[1])
		if e != nil {
			return e
		}
		next, e := l.snapshotPage(block, base, slots[0], records[0])
		if e != nil {
			return e
		}
		local, e := d.read(l.ctx, page.Offset, d.block)
		if e != nil {
			return e
		}
		if !bytes.Equal(next.data, local) {
			return f.ErrCorrupt
		}
		if logical == 0 {
			if !bytes.Equal(old.data, next.data) || old.at != next.at || old.base != next.base || old.logBlock != next.logBlock {
				return f.ErrCorrupt
			}
			if old.at != slots[2] && old.at != slots[1] {
				return f.ErrGap
			}
			proof = f.DirectoryIndexProof{
				RootPage: root, RootOffset: old.base, RootLogBlock: old.logBlock,
				RootSequence: tx[old.at].Sequence, LeafCount: uint32(len(blocks) - 1),
				EmptyBefore: uint32(slots[2] - slots[1] - 1), EmptyTail: uint32(slots[0]),
			}
			routes, e = l.indexBranches(old, uint32(up), blocks, base, slots, records, &proof)
			if e != nil {
				return e
			}
			continue
		}
		old.names, e = l.indexRows(old.data, old.record, uint32(up), before)
		if e != nil {
			return e
		}
		next.names, e = l.indexRows(next.data, next.record, uint32(up), after)
		if e != nil {
			return e
		}
		if bytes.Equal(old.data, next.data) {
			continue
		}
		if old.at != slots[1] || next.at != slots[0] {
			return f.ErrGap
		}
		proof.LogicalLeaf = uint32(logical)
		proof.LogicalNode = routes[logical]
		pairs = append(pairs, indexPair{home, old, next, proof})
	}
	if uint32(before.directories)+2 != uint32(records[1].links) || uint32(after.directories)+2 != uint32(records[0].links) || before.directories <= after.directories {
		return f.ErrCorrupt
	}
	// All remaining names and numbers must still agree. Only removals of
	// directory entries can explain the difference for this first profile.
	remaining := map[uint32]bool{}
	occupied := map[string]bool{}
	for name, no := range after.names {
		if before.names[name] != no || before.ids[no] != after.ids[no] {
			return f.ErrCorrupt
		}
		remaining[no], occupied[name] = true, true
	}
	if len(before.names)-len(after.names) != int(before.directories-after.directories) {
		return f.ErrCorrupt
	}
	for i := range pairs {
		x := &pairs[i]
		if e = l.pair(x.home, now.num, x.old, x.next, want, remaining, occupied, &x.proof); e != nil {
			return e
		}
	}
	return nil
}
