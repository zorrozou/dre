package ext4

import (
	"context"
	"fmt"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type mapper struct {
	// Only for verified earlier orphan metadata. No current bitmap
	// decision is valid until the replacement volume has been checked.
	former *orphanWalk
	prior  *priorTree
	// Optional observer used to compare allocations while walking metadata.
	watch       func(block, count int64) error
	d           *disk
	in          inode
	ctx         context.Context
	seen        *f.WalkGuard
	indexBlocks []int64
	runs        []f.Run
	cursor      int64
}

// push permits explicit logical zeros only when the mapping itself says so.
// Reallocated, unreadable or untrusted spans must never become sparse holes.
func (m *mapper) push(end, physical int64, state f.State, why string) error {
	end = min(end, m.in.size)
	if end < m.cursor {
		return f.ErrCorrupt
	}
	if end == m.cursor {
		return nil
	}
	r := f.Run{Span: f.Span{Offset: m.cursor, Length: end - m.cursor}, State: state, Reason: why}
	if state == f.Data {
		r.Member = m.d.member.ID
		r.Physical = physical
	}
	m.cursor = end
	if n := len(m.runs); n > 0 {
		prev := &m.runs[n-1]
		if prev.State == state && prev.Reason == why && (state != f.Data || prev.Physical+prev.Length == physical) {
			prev.Length += r.Length
			return nil
		}
	}
	if len(m.runs) >= 32768 {
		return f.ErrBudget
	}
	m.runs = append(m.runs, r)
	return nil
}
func (m *mapper) hole(end int64) error { return m.push(end, 0, f.Zero, "sparse range") }
func (d *disk) fixedBlock(b int64) bool {
	header := 1 + (d.groups*d.descSize+d.block-1)/d.block
	if b < d.first+header || d.reservedBlocks[b] {
		return true
	}
	if d.bpg > 0 && b >= d.first {
		x := b - d.first
		slot, off := x/d.bpg, x%d.bpg
		if t := d.tablesBackup; t != nil {
			if off < t.span(d.geometry) && t.slots[slot] {
				return true
			}
		} else if slot < d.groups && off < header+d.placement.extra && d.placement.contains(slot) {
			return true
		}
	}
	i := sort.Search(len(d.tables), func(i int) bool { return d.tables[i] > b }) - 1
	return i >= 0 && b-d.tables[i] < (d.ipg*d.inodeSize+d.block-1)/d.block
}
func (m *mapper) available(no int64) (bool, error) {
	if no <= 0 || no >= m.d.blocks {
		return false, f.ErrRange
	}
	if m.reserved(no) {
		return false, nil
	}
	// Only an explicit expected-file job may consider reused blocks.
	// This produces private alternatives, never an ordinary recovery run.
	if m.prior != nil && m.prior.verify != nil {
		t := m.prior.verify
		if m.in.num != t.num || m.in.gen != t.generation || m.in.size != t.File.Size || m.in.flags&extentFlag == 0 ||
			m.in.deleted || m.in.links == 0 || m.in.dtime != 0 || !m.d.metadata {
			return false, f.ErrCorrupt
		}
		return true, nil
	}
	if m.d.locatingJournal {
		// This provisional mapping only supplies a JBD2 metadata reader.
		// secondaryReady must obtain the exact same mapping with normal
		// allocation checks before any object can be enumerated.
		if m.d.tablesBackup == nil || !m.d.metadata || m.d.journalInode != 8 || m.in.num != 8 || m.in.deleted || m.in.dtime != 0 || m.in.flags&extentFlag == 0 || m.in.size > 131072*m.d.block {
			return false, f.ErrCorrupt
		}
		return true, nil
	}
	used, e := m.d.blockUsed(m.ctx, no)
	if e != nil {
		return false, e
	}
	return used != m.in.deleted, nil
}

// block checks ownership in the current allocation bitmap. For deleted
// objects this excludes blocks now owned by a different file.
func (m *mapper) block(no int64) error {
	ok, e := m.available(no)
	end := m.cursor + m.d.block
	if e != nil {
		if isolated(e) {
			return m.push(end, 0, f.Missing, "allocation state unavailable")
		}
		return e
	}
	if !ok {
		return m.push(end, 0, f.Missing, "allocation conflict or reserved block")
	}
	return m.push(end, no*m.d.block, f.Data, "")
}
func (m *mapper) node(no int64) ([]byte, error) {
	if e := m.seen.Visit(uint64(no)); e != nil {
		return nil, e
	}
	if m.watch == nil && no > 0 && no < m.d.blocks {
		m.indexBlocks = append(m.indexBlocks, no*m.d.block)
	}
	if m.former != nil {
		return m.former.node(m.ctx, m.in, no)
	}
	if m.prior != nil {
		if no <= 0 || no >= m.d.blocks || m.d.metadataBlock(no) {
			return nil, f.ErrCorrupt
		}
		return m.prior.lookup(m.ctx, no, m.d.block)
	}
	ok, e := m.available(no)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	if m.watch != nil {
		if e := m.watch(no, 1); e != nil {
			return nil, e
		}
	}
	return m.d.read(m.ctx, no*m.d.block, m.d.block)
}
func (m *mapper) lost(first, last int64, why string) error {
	if e := m.hole(first * m.d.block); e != nil {
		return e
	}
	return m.push(last*m.d.block, 0, f.Missing, why)
}

func (m *mapper) extents(b []byte, level int, lo, hi int64, external bool) error {
	if level < 0 || level > 5 || len(b) < 12 || u16(b, 0) != 0xf30a || int(u16(b, 6)) != level {
		return f.ErrCorrupt
	}
	n, capacity := int(u16(b, 2)), int(u16(b, 4))
	tail := 12 + capacity*12
	if n > capacity || capacity == 0 || tail > len(b) || n == 0 && level != 0 {
		return f.ErrCorrupt
	}
	if external && (m.prior != nil || m.former != nil) && (n == 0 || capacity != (len(b)-12)/12 || int64(u32(b, 12)) != lo) {
		return f.ErrCorrupt
	}
	if external && m.d.metadata && (tail+4 > len(b) || rawCRC(m.in.seed, b[:tail]) != u32(b, tail)) {
		return f.ErrCorrupt
	}
	if n == 0 && m.in.deleted && m.in.size > 0 {
		return m.lost(lo, hi, "deleted inode has no remaining extents")
	}
	var previous int64 = -1
	for i := 0; i < n; i++ {
		if e := m.ctx.Err(); e != nil {
			return e
		}
		pos := 12 + i*12
		first := int64(u32(b, pos))
		until := hi
		if i+1 < n {
			until = int64(u32(b, pos+12))
		}
		if first < lo || first <= previous || first >= until || until > hi {
			return f.ErrCorrupt
		}
		previous = first
		if m.watch == nil && m.former == nil && first*m.d.block >= m.in.size {
			continue
		}
		if level > 0 {
			block := int64(u32(b, pos+4)) | int64(u16(b, pos+8))<<32
			child, e := m.node(block)
			if e != nil {
				if m.watch != nil || m.former != nil {
					return e
				}
				if isolated(e) {
					if e = m.lost(first, until, "unavailable extent index"); e != nil {
						return e
					}
					continue
				}
				return e
			}
			if e = m.extents(child, level-1, first, until, true); e != nil {
				return e
			}
			continue
		}
		count := int64(u16(b, pos+4))
		unwritten := count > 32768
		if unwritten {
			count -= 32768
		}
		physical := int64(u32(b, pos+8)) | int64(u16(b, pos+6))<<32
		if count == 0 || count > until-first || physical <= 0 || physical > m.d.blocks-count {
			return f.ErrCorrupt
		}
		if e := m.hole(first * m.d.block); e != nil {
			return e
		}
		if m.former != nil {
			if e := m.former.claim(m.ctx, m.in.num, physical, count); e != nil {
				return e
			}
			if unwritten {
				if e := m.push((first+count)*m.d.block, 0, f.Zero, "unwritten prior extent"); e != nil {
					return e
				}
			} else if e := m.push((first+count)*m.d.block, physical*m.d.block, f.Data, "prior extent"); e != nil {
				return e
			}
			continue
		}
		if m.watch != nil {
			if e := m.watch(physical, count); e != nil {
				return e
			}
			// Ownership traversal needs the physical reservation, even for
			// unwritten ranges, but does not read payload or build a delivery.
			if e := m.hole((first + count) * m.d.block); e != nil {
				return e
			}
			continue
		}
		if unwritten {
			if e := m.push((first+count)*m.d.block, 0, f.Zero, "unwritten extent"); e != nil {
				return e
			}
			continue
		}
		for j := int64(0); j < count && m.cursor < m.in.size; j++ {
			if j%256 == 0 {
				if e := m.ctx.Err(); e != nil {
					return e
				}
			}
			if e := m.block(physical + j); e != nil {
				return e
			}
		}
	}
	return nil
}

// pointer walks ext2/3-style direct, single-, double- and triple-indirect
// blocks. A damaged pointer block invalidates its complete dependent range.
func (m *mapper) pointer(no int64, level int) error {
	if m.cursor >= m.in.size {
		return nil
	}
	if e := m.ctx.Err(); e != nil {
		return e
	}
	n := m.d.block / 4
	coverage := m.d.block
	for i := 0; i < level; i++ {
		coverage *= n
	}
	if no == 0 {
		return m.hole(m.cursor + coverage)
	}
	if level == 0 {
		if m.watch != nil {
			if e := m.watch(no, 1); e != nil {
				return e
			}
			return m.hole(m.cursor + m.d.block)
		}
		return m.block(no)
	}
	b, e := m.node(no)
	if e != nil {
		if isolated(e) {
			return m.push(m.cursor+coverage, 0, f.Missing, "unavailable indirect block")
		}
		return e
	}
	for i := 0; i < len(b) && m.cursor < m.in.size; i += 4 {
		if e = m.pointer(int64(u32(b, i)), level-1); e != nil {
			return e
		}
	}
	return nil
}

// inline finds the system.data attribute; its value offset is relative to
// the first in-inode attribute entry, not the start of the inode.
func inline(in inode) (int64, int64, error) {
	b := in.bytes
	if len(b) < 132 {
		return 0, 0, f.ErrCorrupt
	}
	extra := int(u16(b, 128))
	header := 128 + extra
	if extra < 4 || header+4 > len(b) || u32(b, header) != 0xea020000 {
		return 0, 0, f.ErrCorrupt
	}
	base := header + 4
	for p := base; p+16 <= len(b) && u32(b, p) != 0; {
		n := int(b[p])
		end := p + 16 + n
		if end > len(b) {
			return 0, 0, f.ErrCorrupt
		}
		if b[p+1] == 7 && string(b[p+16:end]) == "data" {
			if u32(b, p+4) != 0 {
				return 0, 0, f.ErrCorrupt
			}
			off := int64(base) + int64(u16(b, p+2))
			length := int64(u32(b, p+8))
			if length > 0 && (off < int64((end+3)&^3)+4 || off > int64(len(b))-length) {
				return 0, 0, f.ErrCorrupt
			}
			return off, length, nil
		}
		p = (end + 3) &^ 3
	}
	return 0, 0, f.ErrCorrupt
}
func (d *disk) mapping(ctx context.Context, in inode) ([]f.Run, error) {
	return d.walkMapping(ctx, in, nil, nil)
}

func (d *disk) walkMapping(ctx context.Context, in inode, watch func(int64, int64) error, prior *priorTree) ([]f.Run, error) {
	if in.size == 0 && (watch == nil || in.flags&extentFlag == 0) {
		return nil, nil
	}
	if in.size > 1<<50 {
		return nil, f.ErrRange
	}
	if in.flags&(encryptedFlag|eaInodeFlag|0x4) != 0 {
		return nil, fmt.Errorf("%w: transformed inode", f.ErrCorrupt)
	}
	m := mapper{d: d, in: in, ctx: ctx, watch: watch, prior: prior, seen: f.NewWalkGuard(65536)}
	area := in.bytes[40:100]
	switch {
	case in.flags&inlineFlag != 0:
		off, n, e := inline(in)
		if e != nil || in.size > 60+n || in.flags&extentFlag != 0 {
			return nil, f.ErrCorrupt
		}
		if e = m.push(60, in.loc+40, f.Data, "inode inline"); e != nil {
			return nil, e
		}
		if in.size > 60 {
			if e = m.push(in.size, in.loc+off, f.Data, "system.data"); e != nil {
				return nil, e
			}
		}
	case in.flags&extentFlag != 0:
		if e := m.extents(area, int(u16(area, 6)), 0, 1<<32, false); e != nil {
			return nil, e
		}
		if e := m.hole(in.size); e != nil {
			return nil, e
		}
	default:
		for i := 0; i < 15 && m.cursor < in.size; i++ {
			if e := m.pointer(int64(u32(area, i*4)), max(0, i-11)); e != nil {
				return nil, e
			}
		}
	}
	if m.cursor != in.size {
		return nil, f.ErrCorrupt
	}
	return m.finishRuns()
}
