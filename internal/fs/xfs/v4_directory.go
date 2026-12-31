package xfs

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
	"github.com/zorrozou/dre/pkg/names"
)

type v4Directory struct {
	rows   []entry
	leaves map[uint32]int // multiplicity including stale entries
	stale  map[uint32]bool
	unused []region // byte coordinates within this directory block
	offset int64
}

func (d *disk) v4EntrySize(length int) int64 {
	size := int64(9 + length + 2)
	if d.ftype {
		size++
	}
	return (size + 7) &^ 7
}

// A block-form V4 directory has no address stamp, owner or CRC. Work
// strictly from one committed buffer, optionally checking that the
// current page agrees on every structural byte. Never fill a hole in
// the logged structure from the disk, even if it looks like a name.
func (d *disk) parseV4Directory(ctx context.Context, buf *history.Buffer, raw []byte, owner, parent uint64) (v4Directory, error) {
	var none v4Directory
	if buf == nil || buf.Size() != d.dirBlock || d.dirBlock < 512 || d.dirBlock > 65536 || d.dirBlock%8 != 0 || raw != nil && int64(len(raw)) != d.dirBlock {
		return none, f.ErrCorrupt
	}
	read := func(at, n int64) ([]byte, error) {
		b, e := buf.Read(ctx, f.Span{Offset: at, Length: n})
		if e != nil {
			return nil, e
		}
		if raw != nil && !bytes.Equal(raw[at:at+n], b) {
			return nil, f.ErrCorrupt
		}
		return b, nil
	}
	return d.walkV4Directory(ctx, read, owner, parent)
}

// The same structural checks apply to a current, unlogged page in
// inspection mode. Only parseV4Directory can support a recovery link.
func (d *disk) walkV4Directory(ctx context.Context, read func(int64, int64) ([]byte, error), owner, parent uint64) (v4Directory, error) {
	var none v4Directory
	if d.dirBlock < 512 || d.dirBlock > 65536 || d.dirBlock%8 != 0 {
		return none, f.ErrCorrupt
	}
	h, e := read(0, 16)
	if e != nil {
		return none, e
	}
	if string(h[:4]) != "XD2B" {
		return none, f.ErrCorrupt
	}
	tail, e := read(d.dirBlock-8, 8)
	if e != nil {
		return none, e
	}
	count, stale := int64(u32(tail, 0)), int64(u32(tail, 4))
	if count < 2 || stale > count-2 || count > (d.dirBlock-56)/8 {
		return none, f.ErrCorrupt
	}
	end := d.dirBlock - 8 - count*8
	leaf, e := read(end, count*8)
	if e != nil {
		return none, e
	}
	hashes := make(map[int64]uint32)
	page := v4Directory{leaves: make(map[uint32]int), stale: make(map[uint32]bool)}
	var last uint32
	for i := 0; i < len(leaf); i += 8 {
		hash, addr := u32(leaf, i), int64(u32(leaf, i+4))*8
		if hash < last {
			return none, f.ErrCorrupt
		}
		last = hash
		page.leaves[hash]++
		if addr == 0 {
			page.stale[hash] = true
			stale--
			continue
		}
		if _, dup := hashes[addr]; dup || addr < 16 || addr > end-16 {
			return none, f.ErrCorrupt
		}
		hashes[addr] = hash
	}
	if stale != 0 {
		return none, f.ErrCorrupt
	}
	return d.walkV4Data(ctx, read, owner, parent, h, end, page, hashes, make(map[string]bool), true)
}

// Both single-block and leaf-form directories use the same local
// record tags, lengths, name hashes and bestfree constraints. Only
// logical page zero may contain the two leading dot entries.
func (d *disk) walkV4Data(ctx context.Context, read func(int64, int64) ([]byte, error), owner, parent uint64, h []byte, end int64, page v4Directory, hashes map[int64]uint32, labels map[string]bool, first bool) (v4Directory, error) {
	var none v4Directory
	var wasFree bool
	for at := int64(16); at < end; {
		if e := ctx.Err(); e != nil {
			return none, e
		}
		prefix, e := read(at, 4)
		if e != nil {
			return none, e
		}
		if u16(prefix, 0) == 0xffff {
			n := int64(u16(prefix, 2))
			if wasFree || (first && at < 48) || n < 8 || n%8 != 0 || n > end-at {
				return none, f.ErrCorrupt
			}
			tag, e := read(at+n-2, 2)
			if e != nil {
				return none, e
			}
			if int64(u16(tag, 0)) != at {
				return none, f.ErrCorrupt
			}
			page.unused = append(page.unused, region{at, at + n})
			at += n
			wasFree = true
			continue
		}
		wasFree = false
		hash, ok := hashes[at]
		if !ok || end-at < 16 {
			return none, f.ErrCorrupt
		}
		delete(hashes, at)
		l, e := read(at+8, 1)
		if e != nil {
			return none, e
		}
		length := int(l[0])
		n := d.v4EntrySize(length)
		if length == 0 || n > end-at {
			return none, f.ErrCorrupt
		}
		p, e := read(at, n)
		if e != nil {
			return none, e
		}
		r := entry{number: u64(p, 0), name: string(p[9 : 9+length]), slot: uint32(at / 8)}
		if d.ftype {
			r.kind = p[9+length]
			if r.kind > 8 {
				return none, f.ErrCorrupt
			}
		}
		if r.number == 0 || directoryHash(r.name) != hash || int64(u16(p, int(n-2))) != at ||
			labels[r.name] || bytes.IndexByte(p[9:9+length], 0) >= 0 || bytes.IndexByte(p[9:9+length], '/') >= 0 {
			return none, f.ErrCorrupt
		}
		labels[r.name] = true
		switch r.name {
		case ".", "..":
			if !first || r.kind != 0 && r.kind != 2 || r.name == "." && (at != 16 || r.number != owner) || r.name == ".." && (at != 32 || r.number != parent) {
				return none, f.ErrCorrupt
			}
		default:
			if (first && at < 48) || r.number == owner || r.number == parent {
				return none, f.ErrCorrupt
			}
			if _, e := d.inodeOffset(r.number); e != nil {
				return none, e
			}
			page.rows = append(page.rows, r)
		}
		at += n
	}
	if len(hashes) != 0 || first && (!labels["."] || !labels[".."]) || !v4BestFree(h, page.unused) {
		return none, f.ErrCorrupt
	}
	return page, ctx.Err()
}

// Bestfree is sorted by length. When several records tie at the last
// position, the header may name any of those slots, but not one twice.
func v4BestFree(h []byte, free []region) bool {
	if len(h) < 16 {
		return false
	}
	selected := map[int64]bool{}
	prev := int64(1 << 16)
	for i := 0; i < 3; i++ {
		start, n := int64(u16(h, 4+i*4)), int64(u16(h, 6+i*4))
		if i >= len(free) {
			if n != 0 || start != 0 {
				return false
			}
			continue
		}
		if n < 8 || n > prev || selected[start] {
			return false
		}
		j := sort.Search(len(free), func(j int) bool { return free[j].first >= start })
		if j == len(free) || free[j] != (region{start, start + n}) {
			return false
		}
		prev = n
		selected[start] = true
	}
	for _, w := range free {
		if !selected[w.first] && w.end-w.first > prev {
			return false
		}
	}
	return true
}

func (d *disk) v4Block(ctx context.Context, in inode, parent uint64, live bool) (v4Directory, error) {
	var zero v4Directory
	if !d.v4 || d.v4OwnerSB == nil || d.v4Guard || !d.secondary || !d.cleanEndpoint || d.activeTail != 0 || d.dirLimit ||
		in.lsn>>32 != 1 || in.lsn >= d.logHead || in.links == 0 || in.mode != directory || in.size != d.dirBlock ||
		in.format != extents || in.count != 1 || len(in.v2core) != 96 || u16(in.v2core, 80) != 0 || u64(in.v2core, 64) != uint64(d.dirBlock/d.block) {
		return zero, f.ErrGap
	}
	x, e := d.extent(in.body)
	if e != nil {
		return zero, e
	}
	if x.logical != 0 || x.unwritten || x.length*d.block != d.dirBlock {
		return zero, f.ErrCorrupt
	}
	id, local := x.physical/d.agblocks, x.physical%d.agblocks
	a := &d.groups[id]
	if n, system := a.boundary(local, local+x.length); !system || n != local+x.length || !a.filesOK || !a.spaceOK {
		return zero, f.ErrGap
	}
	pos := x.physical * d.block
	if live && d.v4LastDir[pos] != in.lsn {
		return zero, f.ErrGap
	}
	page := d.dirPages[dirVersion{in.lsn, pos}]
	if page == nil || page.Stamp() != (history.Stamp{Timeline: "xlog/" + d.id, Order: in.lsn}) {
		return zero, f.ErrGap
	}
	var raw []byte
	if live {
		raw, e = d.read(ctx, pos, d.dirBlock)
		if e != nil {
			return zero, e
		}
	}
	v, e := d.parseV4Directory(ctx, page, raw, in.number, parent)
	if e != nil {
		return zero, e
	}
	v.offset = pos
	return v, nil
}

// Join two adjacent parent versions to the child's linked, unlinked,
// and finally released states. The old label comes from the logged
// entry, not from unallocated bytes in the present directory.
func (s *scanner) v4Removed(ctx context.Context, now inode, parent uint64, prefix names.Path, current v4Directory) error {
	d := s.d
	h := s.hist[now.number]
	if len(h) < 2 || current.offset <= 0 || h[0].lsn != now.lsn || h[1].lsn >= now.lsn {
		return nil
	}
	old := h[1]
	if old.gen != now.gen || old.number != now.number || old.format != extents || len(old.body) != 16 ||
		len(now.body) < 16 || !bytes.Equal(old.body, now.body[:16]) {
		return nil
	}
	before, e := d.v4Block(ctx, old, parent, false)
	if e != nil {
		if isolated(e) {
			s.note(now.number, "earlier V4 block directory not corroborated")
			return nil
		}
		return e
	}
	if before.offset != current.offset {
		return nil
	}
	seen := make(map[uint64]int)
	for _, row := range current.rows {
		seen[row.number]++
	}
	for _, row := range before.rows {
		seen[row.number]++
	}
	for _, r := range before.rows {
		if e := ctx.Err(); e != nil {
			return e
		}
		if seen[r.number] != 1 || r.kind != 0 && r.kind != 1 || !current.lost(before, r.name) {
			continue
		}
		at := int64(r.slot) * 8
		end := at + d.v4EntrySize(len(r.name))
		j := sort.Search(len(current.unused), func(i int) bool { return current.unused[i].end > at })
		if j == len(current.unused) {
			continue
		}
		gap := current.unused[j]
		if gap.first > at || gap.end < end {
			continue
		}
		valid, free := d.slot(r.number)
		if !valid || !free {
			continue
		}
		generation, ok := v4RetiredGeneration(r.number, old.lsn, now.lsn, d.logHead, s.hist[r.number])
		if !ok {
			continue
		}
		if _, err := d.inodeAt(ctx, r.number); err != nil {
			if !isolated(err) {
				return err
			}
			continue
		}
		path, ok := prefix.Child(r.name)
		if !ok {
			continue
		}
		n := len(s.links[r.number])
		if e := s.link(r, path, now.number, old.lsn); e != nil {
			return e
		}
		if len(s.links[r.number]) > n {
			link := &s.links[r.number][n]
			reason := fmt.Sprintf("XFS V4 block directory %d, logged slot [%d,%d) at %016x inside later unused range [%d,%d) at %016x, unique stale hash %08x, inode generation %d, historical hint only", now.number, at, end, old.lsn, gap.first, gap.end, now.lsn, directoryHash(r.name), generation)
			s.nameCost += len(reason) - len(link.Reason)
			link.Reason = reason
		}
	}
	return nil
}

// A stale leaf no longer has an address. It can corroborate a previous
// entry only when neither leaf array has another copy of that hash.
// This check does not authenticate bytes remaining in an unused area.
func (v v4Directory) lost(previous v4Directory, name string) bool {
	h := directoryHash(name)
	return previous.leaves[h] == 1 && !previous.stale[h] && v.leaves[h] == 1 && v.stale[h]
}

func v4RetiredGeneration(num, previous, current, head uint64, chain []inode) (uint32, bool) {
	if len(chain) < 3 || previous>>32 != 1 || current>>32 != 1 || previous >= current {
		return 0, false
	}
	gone, cut, kept := chain[0], chain[1], chain[2]
	if num == 0 || gone.number != num || cut.number != num || kept.number != num || gone.mode != 0 ||
		gone.lsn <= current || gone.lsn >= head || gone.lsn>>32 != 1 || gone.links != 0 || kept.gen == math.MaxUint32 ||
		kept.mode != regular || kept.links != 1 || kept.lsn > previous || kept.lsn>>32 != 1 ||
		cut.lsn != current || cut.mode != regular || cut.links != 0 || cut.gen != kept.gen || gone.gen != kept.gen+1 ||
		cut.format != extents || kept.format != extents || kept.count != cut.count || kept.size != cut.size ||
		kept.count > 1<<20 || uint64(len(kept.body)) != kept.count*16 || !bytes.Equal(cut.body, kept.body) {
		return 0, false
	}
	return kept.gen, true
}
