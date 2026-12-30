package xfs

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"math/bits"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
	"github.com/zorrozou/dre/pkg/names"
)

type dirVersion struct {
	lsn uint64
	pos int64
}

// Only XFS_BLFT_DIR_BLOCK_BUF. Each maximal run of dirty 128-byte chunks
// is stored in a distinct data region following the item header.
func journalPage(ctx context.Context, at history.Stamp, h []byte, regions [][]byte) (*history.Buffer, error) {
	return directoryPage(ctx, at, h, regions, 10)
}

func directoryPage(ctx context.Context, at history.Stamp, h []byte, regions [][]byte, kind uint16) (*history.Buffer, error) {
	if len(h) < 24 || le.Uint16(h) != 0x123c || int(le.Uint16(h[2:])) != 1+len(regions) || le.Uint16(h[4:]) != kind<<11 {
		return nil, f.ErrCorrupt
	}
	blocks := int(le.Uint16(h[6:]))
	words := int(le.Uint32(h[16:]))
	if blocks < 1 || blocks > 128 || words != (blocks*4+31)/32 || len(h) != 20+4*words {
		return nil, f.ErrCorrupt
	}
	var parts []history.Patch
	start := -1
	for i := 0; i <= words*32; i++ {
		if i < words*32 && le.Uint32(h[20+(i/32)*4:])&(1<<uint(i%32)) != 0 {
			if i >= blocks*4 {
				return nil, f.ErrCorrupt
			}
			if start < 0 {
				start = i
			}
			continue
		}
		if start < 0 {
			continue
		}
		if len(parts) >= len(regions) || len(regions[len(parts)]) != (i-start)*128 {
			return nil, f.ErrCorrupt
		}
		parts = append(parts, history.Patch{At: at, Offset: int64(start * 128), Data: regions[len(parts)]})
		start = -1
	}
	if len(parts) != len(regions) {
		return nil, f.ErrCorrupt
	}
	return history.NewBuffer(ctx, at, int64(blocks)*512, parts)
}

func (d *disk) rememberDirectories(ctx context.Context, r logRecord) error {
	for _, regions := range r.buffers {
		if len(regions) < 1 || len(regions[0]) < 20 {
			continue
		}
		h := regions[0]
		sector := le.Uint64(h[8:])
		kind := le.Uint16(h[4:]) >> 11
		if kind < 10 || kind > dirNodeType || sector > math.MaxInt64/512 {
			continue
		}
		pos := int64(sector) * 512
		if pos%d.block != 0 || pos > d.blocks*d.block-d.dirBlock {
			continue
		}
		k := dirVersion{r.lsn, pos}
		if kind == dirFreeType || kind == dirLeafNType || kind == dirNodeType {
			if e := d.rememberNode(ctx, k, kind, regions); e != nil {
				return e
			}
			continue
		}
		if kind != 10 {
			if e := d.rememberLeaf(ctx, k, kind, regions); e != nil {
				return e
			}
			continue
		}
		if d.dirPages == nil {
			d.dirPages = map[dirVersion]*history.Buffer{}
		}
		if _, seen := d.dirPages[k]; seen {
			d.dirPages[k] = nil
			continue
		}
		if len(d.dirPages) >= 16384 || d.dirBytes > 32<<20-d.dirBlock {
			d.dirLimit = true
			continue
		}
		d.dirPages[k] = nil
		at := history.Stamp{Timeline: "xlog/" + d.id, Order: r.lsn}
		b, e := journalPage(ctx, at, h, regions[1:])
		if e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if b.Size() != d.dirBlock {
			continue
		}
		d.dirBytes += b.Size()
		d.dirPages[k] = b
	}
	return nil
}

func directoryHash(s string) uint32 {
	var h uint32
	for i := 0; i < len(s); i++ {
		h = bits.RotateLeft32(h, 7) ^ uint32(s[i])
	}
	return h
}

// Validate only the fields needed by the block directory's leaf index.
// Bytes in the unallocated middle of the block are neither required nor
// materialized. The authenticated log protects this pre-writeback page.
func (d *disk) blockNames(ctx context.Context, old inode, parent uint64) ([]entry, error) {
	if old.format != extents || old.count != 1 || old.size != d.dirBlock {
		return nil, f.ErrGap
	}
	ranges, e := d.fork(ctx, old)
	if e != nil {
		return nil, e
	}
	if len(ranges) != 1 || ranges[0].unwritten || ranges[0].logical != 0 || ranges[0].length*d.block != d.dirBlock {
		return nil, f.ErrCorrupt
	}
	pos := ranges[0].physical * d.block
	page := d.dirPages[dirVersion{old.lsn, pos}]
	if page == nil || page.Stamp() != (history.Stamp{Timeline: "xlog/" + d.id, Order: old.lsn}) || page.Size() != d.dirBlock {
		return nil, f.ErrGap
	}
	return d.indexedNames(ctx, page, pos, old.number, parent)
}

func (d *disk) indexedNames(ctx context.Context, b *history.Buffer, pos int64, owner, parent uint64) ([]entry, error) {
	read := func(start, n int64) ([]byte, error) { return b.Read(ctx, f.Span{Offset: start, Length: n}) }
	h, e := read(0, 64)
	if e != nil {
		return nil, e
	}
	if string(h[:4]) != "XDB3" || u64(h, 8) != uint64(pos/512) || !bytes.Equal(h[24:40], d.meta) || u64(h, 40) != owner {
		return nil, f.ErrCorrupt
	}
	tail, e := read(b.Size()-8, 8)
	if e != nil {
		return nil, e
	}
	n, stale := int64(u32(tail, 0)), int64(u32(tail, 4))
	if n < 2 || stale > n-2 || n > (b.Size()-72)/8 {
		return nil, f.ErrCorrupt
	}
	start := b.Size() - 8 - 8*n
	leaves, e := read(start, n*8)
	if e != nil {
		return nil, e
	}
	var rows []entry
	var last uint32
	labels := map[string]bool{}
	occupied := make([]bool, b.Size()/8)
	for j := 0; j < len(leaves); j += 8 {
		hash, idx := u32(leaves, j), u32(leaves, j+4)
		if hash < last {
			return nil, f.ErrCorrupt
		}
		last = hash
		if idx == 0 {
			stale--
			continue
		}
		at := int64(idx) * 8
		r, e := d.indexedEntry(ctx, b, at, start, hash, occupied)
		if e != nil {
			return nil, e
		}
		if labels[r.name] {
			return nil, f.ErrCorrupt
		}
		labels[r.name] = true
		switch r.name {
		case ".", "..":
			if (r.kind != 0 && r.kind != 2) || (r.name == "." && r.number != owner) || (r.name == ".." && r.number != parent) {
				return nil, f.ErrCorrupt
			}
		default:
			rows = append(rows, r)
		}
	}
	if !labels["."] || !labels[".."] || stale != 0 {
		return nil, f.ErrCorrupt
	}
	return rows, nil
}

// Check one removed directory below a still identifiable parent. Parent
// links, directory pages, and child incarnations each have a time interval.
func (s *scanner) removedDirectory(ctx context.Context, name names.Path, id uint64, parent inode, upper uint64) error {
	d := s.d
	chain := s.hist[id]
	if len(chain) < 2 || chain[0].number != id || chain[0].mode != 0 || chain[0].links != 0 {
		return nil
	}
	valid, free := d.slot(id)
	if !valid || !free {
		return nil
	}
	retired := chain[0]
	// Removing the final directory entry and freeing the directory inode
	// can be committed separately. A zero-link image between those events
	// must belong to the same incarnation and contain no remaining names.
	until, at := retired.lsn, 1
	for ; at < len(chain); at++ {
		v := chain[at]
		if v.number != id || v.mode != directory || v.birth == 0 || v.birth != retired.birth ||
			v.gen+1 != retired.gen || v.lsn >= until {
			return nil
		}
		if v.links != 0 {
			break
		}
		if v.format != local || v.count != 0 {
			return nil
		}
		rows, p, e := d.short(v)
		if e != nil || len(rows) != 0 || p != parent.number {
			return nil
		}
		until = v.lsn
	}
	if at >= len(chain) || until > upper {
		return nil
	}
	version := chain[at]
	if version.lsn < parent.lsn || version.lsn >= upper {
		return nil
	}
	now, e := d.inodeAt(ctx, id)
	if e != nil {
		return e
	}
	if now.mode != 0 || now.links != 0 || now.gen != retired.gen || now.birth != retired.birth || now.lsn != retired.lsn {
		return f.ErrCorrupt
	}
	// At the time of the link the directory must already have existed.
	exists := false
	for _, v := range chain[at:] {
		if v.mode != directory || v.birth != version.birth || v.gen != version.gen || v.links == 0 {
			break
		}
		if v.lsn <= parent.lsn {
			exists = true
			break
		}
	}
	if !exists {
		return nil
	}
	var rows []entry
	if version.format == local {
		var p uint64
		rows, p, e = d.short(version)
		if p != parent.number {
			return f.ErrCorrupt
		}
	} else {
		rows, e = d.blockNames(ctx, version, parent.number)
	}
	if e != nil {
		return e
	}
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.name]++
	}
	for _, r := range rows {
		if e = ctx.Err(); e != nil {
			return e
		}
		if counts[r.name] != 1 || r.kind != 0 && r.kind != 1 {
			continue
		}
		child := s.hist[r.number]
		if len(child) < 2 || child[0].mode != 0 || child[0].lsn <= version.lsn {
			continue
		}
		same := false
		for _, v := range child[1:] {
			if v.mode != regular || v.birth != child[0].birth || v.gen+1 != child[0].gen {
				break
			}
			if v.lsn <= version.lsn {
				same = v.links > 0
				break
			}
		}
		if !same {
			continue
		}
		path, ok := name.Child(r.name)
		if !ok {
			continue
		}
		n := len(s.links[r.number])
		if e = s.link(r, path, id, version.lsn); e != nil {
			return e
		}
		if len(s.links[r.number]) > n {
			s.links[r.number][n].Reason = fmt.Sprintf("committed XFS directory %d LSN %016x, parent %d LSN %016x, historical link only", id, version.lsn, parent.number, parent.lsn)
		}
	}
	return nil
}

// Check the tag, name hash and exact bytes of a log-sourced data entry.
// Both block and leaf directories use an offset within the data page.
func (d *disk) indexedEntry(ctx context.Context, b *history.Buffer, at, start int64, hash uint32, occupied []bool) (entry, error) {
	read := func(start, n int64) ([]byte, error) { return b.Read(ctx, f.Span{Offset: start, Length: n}) }
	if start < 0 || start > b.Size() || int64(len(occupied)) < b.Size()/8 {
		return entry{}, f.ErrCorrupt
	}
	if at < 64 || at > start-10 {
		return entry{}, f.ErrCorrupt
	}
	prefix, e := read(at, 9)
	if e != nil {
		return entry{}, e
	}
	length := int64(prefix[8])
	if length == 0 || u16(prefix, 0) == 0xffff {
		return entry{}, f.ErrCorrupt
	}
	size := 9 + length + 2
	if d.ftype {
		size++
	}
	size = (size + 7) &^ 7
	if size > start-at {
		return entry{}, f.ErrCorrupt
	}
	for i := at / 8; i < (at+size)/8; i++ {
		if occupied[i] {
			return entry{}, f.ErrCorrupt
		}
		occupied[i] = true
	}
	p, e := read(at, size)
	if e != nil {
		return entry{}, e
	}
	r := entry{number: u64(p, 0), name: string(p[9 : 9+length])}
	if d.ftype {
		r.kind = p[9+length]
	}
	if int64(u16(p, int(size-2))) != at || directoryHash(r.name) != hash || r.number == 0 {
		return entry{}, f.ErrCorrupt
	}
	return r, nil
}
