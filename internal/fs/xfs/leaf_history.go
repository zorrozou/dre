package xfs

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
	"github.com/zorrozou/dre/pkg/names"
)

// Internal V5 log buffer types. Keep leaf evidence independent from block
// directories. A single observation can supply only a name hint.
const (
	leafDataType        = 11
	leafIndexType       = 13
	firstLeafByte int64 = 1 << 35
	maxLeafData         = 16
	leafMemory          = 16 << 20
)

type leafPage struct {
	kind uint16
	buf  *history.Buffer
}

func (d *disk) rememberLeaf(ctx context.Context, k dirVersion, kind uint16, regions [][]byte) error {
	if d.leafLimit || d.v4 || d.external || d.secondary {
		return nil
	}
	if d.leafPages == nil {
		d.leafPages = make(map[dirVersion]leafPage)
	}
	if _, ok := d.leafPages[k]; ok {
		d.leafPages[k] = leafPage{}
		return nil
	}
	if len(d.leafPages) >= 8192 || d.leafBytes > leafMemory-d.dirBlock {
		d.leafLimit = true
		d.leafPages = nil
		return nil
	}
	d.leafPages[k] = leafPage{}
	stamp := history.Stamp{Timeline: "xlog/" + d.id, Order: k.lsn}
	b, err := directoryPage(ctx, stamp, regions[0], regions[1:], kind)
	if err != nil {
		return ctx.Err()
	}
	if b.Size() != d.dirBlock {
		return nil
	}
	d.leafPages[k] = leafPage{kind, b}
	d.leafBytes += d.dirBlock
	return nil
}

// Require a dense inline data fork followed by exactly one separate
// leaf1 index. No external btree, holes or overlapping physical mappings.
func (d *disk) leafPositions(ctx context.Context, old inode) ([]int64, int64, error) {
	if d.block <= 0 || d.dirBlock < 512 || d.dirBlock > 65536 || d.dirBlock%d.block != 0 || old.size <= 0 || old.size%d.dirBlock != 0 || old.size/d.dirBlock > maxLeafData || old.format != extents || old.count < 2 || old.count > maxLeafData+1 {
		return nil, 0, f.ErrGap
	}
	spans, err := d.fork(ctx, old)
	if err != nil {
		return nil, 0, err
	}
	unit := d.dirBlock / d.block
	var pages []int64
	var leaf int64
	for i, r := range spans {
		if r.unwritten || r.physical <= 0 || r.length <= 0 || r.length%unit != 0 || r.physical > d.blocks-r.length {
			return nil, 0, f.ErrCorrupt
		}
		for _, p := range spans[:i] {
			if p.physical < r.physical+r.length && r.physical < p.physical+p.length {
				return nil, 0, f.ErrCorrupt
			}
		}
		if i == len(spans)-1 {
			if r.logical != firstLeafByte/d.block || r.length != unit || int64(len(pages)) != old.size/d.dirBlock {
				return nil, 0, f.ErrCorrupt
			}
			leaf = r.physical * d.block
			continue
		}
		if r.logical != int64(len(pages))*unit || r.length > old.size/d.block-r.logical {
			return nil, 0, f.ErrCorrupt
		}
		for j := int64(0); j < r.length; j += unit {
			pages = append(pages, (r.physical+j)*d.block)
		}
	}
	if leaf <= 0 || len(pages) == 0 {
		return nil, 0, f.ErrGap
	}
	return pages, leaf, nil
}

func (d *disk) leafBuffer(lsn uint64, pos int64, kind uint16) (*history.Buffer, error) {
	k := dirVersion{lsn, pos}
	if d.dirLimit || d.leafLimit {
		return nil, f.ErrGap
	}
	if _, conflict := d.nodePages[k]; conflict {
		return nil, f.ErrCorrupt
	}
	if _, conflict := d.dirPages[k]; conflict {
		return nil, f.ErrCorrupt
	}
	p, ok := d.leafPages[k]
	if !ok {
		return nil, nil
	}
	if p.kind != kind || p.buf == nil || p.buf.Size() != d.dirBlock || p.buf.Stamp() != (history.Stamp{Timeline: "xlog/" + d.id, Order: lsn}) {
		return nil, f.ErrCorrupt
	}
	return p.buf, nil
}

// Each present data page must be covered exactly once by its indexed
// entries and well-formed free regions. Check the tags without consuming
// any unlogged bytes inside the free regions.
func leafCoverage(ctx context.Context, b *history.Buffer, used []bool, best uint16) error {
	if b == nil || b.Size() < 64 || b.Size() > 65536 || b.Size()%8 != 0 || int64(len(used)) != b.Size()/8 {
		return f.ErrCorrupt
	}
	// The three longest free regions are sorted by descending length.
	// Equal lengths need not be in physical order.
	table, err := b.Read(ctx, f.Span{Offset: 48, Length: 12})
	if err != nil {
		return err
	}
	if u16(table, 2) != best {
		return f.ErrCorrupt
	}
	var matched [3]bool
	for i := range matched {
		off, n := u16(table, i*4), u16(table, i*4+2)
		if (off == 0) != (n == 0) || i > 0 && n > u16(table, i*4-2) {
			return f.ErrCorrupt
		}
		matched[i] = off == 0
	}
	var afterFree bool
	for at := int64(64); at < b.Size(); {
		if used[at/8] {
			afterFree = false
			at += 8
			continue
		}
		if afterFree {
			return f.ErrCorrupt
		}
		afterFree = true
		h, e := b.Read(ctx, f.Span{Offset: at, Length: 4})
		if e != nil {
			return e
		}
		n := int64(u16(h, 2))
		if u16(h, 0) != 0xffff || n < 8 || n%8 != 0 || n > b.Size()-at {
			return f.ErrCorrupt
		}
		tag, e := b.Read(ctx, f.Span{Offset: at + n - 2, Length: 2})
		if e != nil {
			return e
		}
		if int64(u16(tag, 0)) != at {
			return f.ErrCorrupt
		}
		for j := at / 8; j < (at+n)/8; j++ {
			if used[j] {
				return f.ErrCorrupt
			}
		}
		listed := false
		for i, ok := range matched {
			if int64(u16(table, 4*i)) == at {
				if listed || ok || int64(u16(table, 4*i+2)) != n {
					return f.ErrCorrupt
				}
				listed, matched[i] = true, true
			}
		}
		if !listed && n > int64(u16(table, 10)) {
			return f.ErrCorrupt
		}
		at += n
	}
	if !matched[0] || !matched[1] || !matched[2] {
		return f.ErrCorrupt
	}
	return ctx.Err()
}

// The complete sorted index, including stale entries and the free-space
// table, must be present in this exact commit. A data page not touched
// in the transaction supplies no names. Never read its present-day image.
func (d *disk) leafNames(ctx context.Context, old inode, parent uint64, pages []int64, leaf int64, capture map[uint32]uint32) ([]entry, error) {
	if len(pages) == 0 || len(pages) > maxLeafData || leaf <= 0 || d.dirBlock < 512 || d.dirBlock > 65536 || d.dirBlock%512 != 0 {
		return nil, f.ErrCorrupt
	}
	b, err := d.leafBuffer(old.lsn, leaf, leafIndexType)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, f.ErrGap
	}
	h, err := b.Read(ctx, f.Span{Length: 64})
	if err != nil {
		return nil, err
	}
	if u64(h, 0) != 0 || u16(h, 8) != 0x3df1 || u16(h, 10) != 0 || u64(h, 16) != uint64(leaf/512) || !bytes.Equal(h[32:48], d.meta) || u64(h, 48) != old.number || u32(h, 60) != 0 {
		return nil, f.ErrCorrupt
	}
	n, stale := int64(u16(h, 56)), int64(u16(h, 58))
	size := 4 + 2*int64(len(pages))
	if n < 2 || n > 1024 || stale > n-2 || 64+n*8 > d.dirBlock-size {
		return nil, f.ErrCorrupt
	}
	tail, err := b.Read(ctx, f.Span{Offset: d.dirBlock - size, Length: size})
	if err != nil {
		return nil, err
	}
	if u32(tail, len(tail)-4) != uint32(len(pages)) {
		return nil, f.ErrCorrupt
	}
	index, err := b.Read(ctx, f.Span{Offset: 64, Length: n * 8})
	if err != nil {
		return nil, err
	}
	return d.loggedLeafEntries(ctx, old, parent, pages, tail[:len(tail)-4], index, stale, capture, false, nil)
}

func (d *disk) loggedLeafEntries(ctx context.Context, old inode, parent uint64, pages []int64, tail, index []byte, stale int64, capture map[uint32]uint32, complete bool, w *dirPagesAt) ([]entry, error) {
	if len(tail) != len(pages)*2 || len(index)%8 != 0 || len(index) < 16 {
		return nil, f.ErrCorrupt
	}
	var err error
	data := make([]*history.Buffer, len(pages))
	used := make([][]bool, len(pages))
	for i, pos := range pages {
		best := u16(tail, 2*i)
		if int64(best) > d.dirBlock-64 || best%8 != 0 {
			return nil, f.ErrCorrupt
		}
		data[i], err = d.leafBuffer(w.stamp(pos, old.lsn), pos, leafDataType)
		if err != nil {
			return nil, err
		}
		if data[i] == nil {
			if i == 0 || complete {
				return nil, f.ErrGap
			}
			continue
		}
		header, e := data[i].Read(ctx, f.Span{Length: 64})
		if e != nil {
			return nil, e
		}
		if string(header[:4]) != "XDD3" || u64(header, 8) != uint64(pos/512) || !bytes.Equal(header[24:40], d.meta) || u64(header, 40) != old.number || u16(header, 50) != best {
			return nil, f.ErrCorrupt
		}
		used[i] = make([]bool, d.dirBlock/8)
	}
	labels := map[string]bool{}
	slots := map[uint32]bool{}
	hashes := map[uint32]int{}
	var rows []entry
	var last uint32
	for off := 0; off < len(index); off += 8 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hash, idx := u32(index, off), u32(index, off+4)
		if hash < last {
			return nil, f.ErrCorrupt
		}
		last = hash
		if idx == 0 {
			stale--
			continue
		}
		page, at := int64(idx)*8/d.dirBlock, int64(idx)*8%d.dirBlock
		if page >= int64(len(data)) || at < 64 || at > d.dirBlock-16 || slots[idx] {
			return nil, f.ErrCorrupt
		}
		slots[idx] = true
		hashes[hash]++
		if capture != nil {
			if capture[hash] != 0 {
				return nil, f.ErrCorrupt
			}
			capture[hash] = idx
		}
		if data[page] == nil {
			continue
		}
		r, e := d.indexedEntry(ctx, data[page], at, d.dirBlock, hash, used[page])
		if e != nil {
			return nil, e
		}
		if strings.ContainsAny(r.name, "/\x00") || labels[r.name] || r.kind > 8 {
			return nil, f.ErrCorrupt
		}
		labels[r.name] = true
		switch r.name {
		case ".", "..":
			if page != 0 || r.kind != 2 || r.name == "." && (at != 64 || r.number != old.number) || r.name == ".." && (at != 80 || r.number != parent) {
				return nil, f.ErrCorrupt
			}
		default:
			if capture != nil && r.kind != 1 {
				return nil, f.ErrCorrupt
			}
			if r.kind == 1 && w.observed(idx, pages[page], old.lsn) {
				rows = append(rows, r)
			}
		}
	}
	for i, b := range data {
		if b != nil {
			if err := leafCoverage(ctx, b, used[i], u16(tail, 2*i)); err != nil {
				return nil, err
			}
		}
	}
	if !labels["."] || !labels[".."] || stale != 0 || hashes[directoryHash(".")] != 1 || hashes[directoryHash("..")] != 1 {
		return nil, f.ErrCorrupt
	}
	unique := rows[:0]
	for _, r := range rows {
		if hashes[directoryHash(r.name)] == 1 {
			unique = append(unique, r)
		}
	}
	return unique, nil
}

func (s *scanner) collectLeafHints(ctx context.Context, old inode, parent uint64, prefix names.Path) error {
	d := s.d
	if d.v4 || d.external || d.secondary || d.detached() || !d.ftype || !d.cleanEndpoint || d.activeTail != 0 || d.leafLimit || s.leafStopped || len(d.leafPages) == 0 ||
		old.mode != directory || old.realtime || old.links == 0 || old.gen == 0 || old.birth == 0 || old.lsn>>32 != 1 || old.lsn >= d.logHead || old.number == 0 || parent == 0 {
		return nil
	}
	if _, ok := aliasCommit(s.hist[old.number], old.lsn); !ok {
		return nil
	}
	pages, leaf, err := d.leafPositions(ctx, old)
	kind := "leaf1"
	var rows []entry
	if err == nil {
		rows, err = d.leafNames(ctx, old, parent, pages, leaf, nil)
	} else if isolated(err) && len(d.nodePages) > 0 {
		rows, err = d.nodeNames(ctx, old, parent)
		kind = "node"
	}
	if err != nil {
		if isolated(err) {
			return nil
		}
		return err
	}
	return s.rememberNames(ctx, old, prefix, rows, kind)
}
func (s *scanner) rememberNames(ctx context.Context, old inode, prefix names.Path, rows []entry, kind string) error {
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.linkedBeforeRetirement(r, old.lsn, old.lsn+1) {
			continue
		}
		name, ok := prefix.Child(r.name)
		if !ok || name.String() == "" {
			continue
		}
		if s.leafHints == nil {
			s.leafHints = make(map[uint64][]f.Link)
		}
		hints := s.leafHints[r.number]
		if len(hints) >= 256 {
			continue
		}
		seen := false
		for _, a := range hints {
			if a.Path == name.String() && a.Original == name.Original() {
				seen = true
				break
			}
		}
		if seen {
			continue
		}
		cost := name.Cost() + 320
		if s.leafCost > 8<<20-cost {
			s.leafStopped = true
			s.note(0, "historical leaf name budget reached")
			return nil
		}
		s.leafCost += cost
		why := fmt.Sprintf("XFS %s index and data in log record %016x, historical name hint only, ancestors not proven", kind, old.lsn)
		s.leafHints[r.number] = append(hints, f.Named(f.Link{Parent: strconv.FormatUint(old.number, 10), Visibility: f.Deleted, Reason: why}, name))
	}
	return nil
}

// Merge only at presentation time. These links cannot drive an unlink,
// alias change, generation match, file selection or a path-based grant.
func (s *scanner) appendLeafHints(base []f.Link, id uint64) []f.Link {
	for _, hint := range s.leafHints[id] {
		if len(base) >= 1024 {
			break
		}
		seen := false
		for i, v := range base {
			if v.Path == hint.Path && v.Original == hint.Original {
				if o := s.grown[id]; o.matches(v) && o.matches(hint) {
					base[i].Reason = hint.Reason + fmt.Sprintf(", also recorded before directory growth at %016x", o.compact)
				}
				seen = true
				break
			}
		}
		if !seen {
			base = append(base, hint)
		}
	}
	return base
}
