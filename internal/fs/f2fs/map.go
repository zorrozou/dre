package f2fs

import (
	"context"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const entries = 1018

type mapping struct {
	cp        *checkpoint
	x         inode
	runs      []f.Run
	pos       int64
	seen      map[uint32]bool
	allocated uint64
	unknown   bool
	scanned   int
}

func (m *mapping) emit(n int64, addr uint32, state f.State, reason string) error {
	r := f.Run{Span: f.Span{Offset: m.pos, Length: min(n*blockSize, m.x.size-m.pos)}, State: state, Reason: reason}
	if r.Length < 1 {
		return f.ErrCorrupt
	}
	if state == f.Data {
		r.Member = m.cp.member.ID
		r.Physical = int64(addr) * blockSize
	}
	if state == f.Missing {
		m.unknown = true
	}
	m.pos += r.Length
	if len(m.runs) > 0 {
		p := &m.runs[len(m.runs)-1]
		if p.State == r.State && p.Reason == r.Reason && (state != f.Data || p.Physical+p.Length == r.Physical) {
			p.Length += r.Length
			return nil
		}
	}
	if len(m.runs) >= 32768 {
		return f.ErrBudget
	}
	m.runs = append(m.runs, r)
	return nil
}
func (m *mapping) addresses(ctx context.Context, p page, start, end int) error {
	for i := start; i < end && m.pos < m.x.size; i += 4 {
		if e := ctx.Err(); e != nil {
			return e
		}
		m.scanned++
		if m.scanned > 1<<20 {
			return f.ErrBudget
		}
		addr := u32(p.b, i)
		if addr == 0 {
			if e := m.emit(1, 0, f.Zero, "null address at pinned checkpoint"); e != nil {
				return e
			}
			continue
		}
		m.allocated++
		state, why := f.Data, ""
		if addr == math.MaxUint32 || addr == math.MaxUint32-1 {
			state, why = f.Missing, "reserved or compressed address"
		} else if e := m.cp.owner(ctx, addr, p.id, p.version, (i-start)/4, false); e != nil {
			if !damage(e) {
				return e
			}
			state, why = f.Missing, "summary, version or segment ownership unavailable"
		}
		if e := m.emit(1, addr, state, why); e != nil {
			return e
		}
	}
	return nil
}
func (m *mapping) child(ctx context.Context, id, offset uint32, depth int) error {
	n := int64(entries)
	for i := 1; i < depth; i++ {
		n *= entries
	}
	if id == 0 {
		return m.emit(n, 0, f.Zero, "absent indirect node at pinned checkpoint")
	}
	if m.seen[id] {
		return f.ErrCorrupt
	}
	if len(m.seen) >= 4096 {
		return f.ErrBudget
	}
	m.seen[id] = true
	m.allocated++
	p, e := m.cp.node(ctx, id, m.x.id, offset)
	if e != nil {
		if !damage(e) {
			return e
		}
		return m.emit(n, 0, f.Missing, "missing or inconsistent node reference")
	}
	if depth == 1 {
		return m.addresses(ctx, p, 0, entries*4)
	}
	step := uint32(1)
	if depth == 3 {
		step = entries + 1
	}
	for i := uint32(0); i < entries && m.pos < m.x.size; i++ {
		if e = m.child(ctx, u32(p.b, int(i*4)), offset+1+step*i, depth-1); e != nil {
			return e
		}
	}
	return nil
}
func (c *checkpoint) runs(ctx context.Context, x inode) ([]f.Run, error) {
	if x.size == 0 {
		return nil, nil
	}
	if x.b[3]&2 != 0 {
		if x.size > int64(x.limit-x.start-4) || x.b[3]&8 == 0 {
			return nil, f.ErrCorrupt
		}
		return []f.Run{{Span: f.Span{Length: x.size}, Member: c.member.ID, Physical: int64(x.address)*blockSize + int64(x.start+4), State: f.Data, Reason: "inline bytes in inode"}}, nil
	}
	m := mapping{cp: c, x: x, allocated: 1, seen: map[uint32]bool{x.id: true}}
	if u32(x.b, 76) != 0 {
		m.allocated++
	} // Separate xattr node, never mapped as payload.
	if e := m.addresses(ctx, x.page, x.start, x.limit); e != nil {
		return nil, e
	}
	offsets := [5]uint32{1, 2, 3, 4 + entries, 5 + 2*entries}
	for i, depth := range []int{1, 1, 2, 2, 3} {
		if m.pos >= x.size {
			break
		}
		if e := m.child(ctx, u32(x.b, 4052+4*i), offsets[i], depth); e != nil {
			return nil, e
		}
	}
	if m.pos != x.size || m.allocated > u64(x.b, 24) || !m.unknown && m.allocated != u64(x.b, 24) {
		return nil, f.ErrCorrupt
	}
	// If a missing subtree hides a block-count discrepancy, don't
	// present unrelated null pointers as independently known zeros.
	if m.allocated != u64(x.b, 24) {
		for i := range m.runs {
			if m.runs[i].State == f.Zero {
				m.runs[i].State = f.Missing
				m.runs[i].Reason = "incomplete tree cannot confirm a sparse region"
			}
		}
	}
	return m.runs, nil
}
