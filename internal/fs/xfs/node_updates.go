package xfs

import (
	"bytes"
	"context"
	"fmt"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// A page is read only from the last complete log item describing it.
// No read may fill a byte missing from that item using an older page.
// The full ordered list includes non-directory and cancelled buffers.
type nodeWrite struct {
	at   uint64
	span f.Span
	kind uint16
}
type nodeJournal struct {
	buckets                    bucketLog
	writes                     []nodeWrite // newest first
	invalid, complete, limited bool
}

const maxNodeWrites = 65536

func (d *disk) recordNodeWrites(r logRecord) {
	j := &d.nodeLog
	if d.v4 || d.external || d.secondary || j.invalid {
		return
	}
	for _, parts := range r.buffers {
		span, e := d.bufferTarget(parts)
		if e != nil || len(j.writes) >= maxNodeWrites || len(j.writes) > 0 && r.lsn > j.writes[len(j.writes)-1].at {
			j.limited = len(j.writes) >= maxNodeWrites
			j.invalid = true
			j.writes = nil
			return
		}
		j.buckets.observe(d, r, span, parts)
		j.writes = append(j.writes, nodeWrite{r.lsn, span, le.Uint16(parts[0][4:])})
	}
}

type dirPagesAt struct {
	stamps map[int64]uint64
	fresh  map[uint32]bool
}

func (p *dirPagesAt) stamp(pos int64, at uint64) uint64 {
	if p == nil {
		return at
	}
	return p.stamps[pos]
}

func (p *dirPagesAt) mark(index []byte) {
	if p == nil {
		return
	}
	for off := 4; off < len(index); off += 8 {
		if idx := u32(index, off); idx != 0 {
			p.fresh[idx] = true
		}
	}
}

// A new name must have both its index slot and its directory entry in
// the same current record. Unchanged pages can only constrain the proof.
func (p *dirPagesAt) observed(idx uint32, pos int64, at uint64) bool {
	return p == nil || p.fresh[idx] && p.stamps[pos] == at
}

func (d *disk) nodeCoordinates(layout nodeLayout) map[int64]uint16 {
	out := map[int64]uint16{layout.free: dirFreeType}
	for _, pos := range layout.data {
		out[pos] = leafDataType
	}
	for id, pos := range layout.index {
		out[pos] = dirLeafNType
		if int64(id) == firstLeafByte/d.block {
			out[pos] = dirNodeType
		}
	}
	return out
}

func (p *dirPagesAt) apply(ctx context.Context, logs []nodeWrite, roles map[int64]uint16, unit int64, prev, at uint64, expenses *int) error {
	if prev > at || unit <= 0 || len(roles) == 0 || len(roles) > maxNodeIndex+maxLeafData+1 {
		return f.ErrCorrupt
	}
	if p.stamps == nil {
		if prev != at {
			return f.ErrGap
		}
		p.stamps = make(map[int64]uint64, len(roles))
	}
	p.fresh = map[uint32]bool{}
	start := sort.Search(len(logs), func(i int) bool { return logs[i].at <= at })
	for _, row := range logs[start:] {
		if row.at < prev || row.at == prev && prev != at {
			break
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		*expenses += len(roles)
		if *expenses > 4<<20 {
			return f.ErrBudget
		}
		for pos, kind := range roles {
			if row.span.Offset >= pos+unit || row.span.End() <= pos {
				continue
			}
			// An intervening unaccounted write or a partial overlap breaks
			// continuity. Do not infer the page from an inode-only change.
			if row.at != at || row.span.Offset != pos || row.span.Length != unit || row.kind != kind<<11 || p.stamps[pos] >= at {
				return f.ErrCorrupt
			}
			p.stamps[pos] = at
		}
	}
	if len(p.stamps) != len(roles) {
		return f.ErrGap
	}
	return ctx.Err()
}

// Only one stable layout over a bounded sequence is eligible. The
// oldest selected state must be fully represented in that one commit.
func (s *scanner) collectNodeUpdates(ctx context.Context, in inode, parent uint64, prefix names.Path) error {
	d := s.d
	j := &d.nodeLog
	if d.v4 || d.external || d.secondary || d.detached() || !d.ftype || !d.cleanEndpoint || d.activeTail != 0 || d.leafLimit || d.nodeLimit || s.leafStopped || d.dirLimit ||
		!j.complete || j.invalid || len(j.writes) == 0 || s.nodeStopped || len(d.nodePages) == 0 || parent != d.root || in.number == d.root || in.count < 3 || in.number == 0 || parent == 0 {
		return nil
	}
	h := s.hist[in.number]
	if len(h) < 2 || len(h) > 32 {
		return nil
	}
	// Directory creation can commit while the inode is still in short
	// form. Select only the contiguous lifetime of the latest layout.
	last := h[0]
	start := 0
	for i := 1; i < len(h); i++ {
		a, b := h[i], h[i-1]
		if a.lsn >= b.lsn || a.number != last.number || a.gen != last.gen || a.birth != last.birth || a.mode != directory || a.realtime || a.links == 0 || a.format != last.format || a.count != last.count || a.size != last.size || !bytes.Equal(a.body, last.body) {
			break
		}
		start = i
	}
	if start == 0 {
		return nil
	}
	h = h[:start+1]
	oldest := h[start]
	layout, e := d.nodeLayout(ctx, oldest)
	if e != nil {
		return e
	}
	roles := d.nodeCoordinates(layout)
	var pages dirPagesAt
	prev := oldest.lsn
	for i := len(h) - 1; i >= 0; i-- {
		old := h[i]
		if old.birth != in.birth || old.gen != in.gen || old.number != in.number || old.mode != directory || old.realtime || old.links == 0 || old.gen == 0 || old.birth == 0 || old.lsn>>32 != 1 || old.lsn >= d.logHead ||
			old.format != oldest.format || old.count != oldest.count || old.size != oldest.size || !bytes.Equal(old.body, oldest.body) || i < len(h)-1 && old.lsn <= prev {
			return f.ErrGap
		}
		if _, ok := aliasCommit(s.hist[in.number], old.lsn); !ok {
			return f.ErrCorrupt
		}
		s.nodeWork += maxNodeEntries
		if s.nodeWork > 4<<20 {
			return f.ErrBudget
		}
		if e := pages.apply(ctx, j.writes, roles, d.dirBlock, prev, old.lsn, &s.nodeWork); e != nil {
			return e
		}
		rows, e := d.namesAtPages(ctx, old, parent, layout, &pages)
		if e != nil {
			return e
		}
		if prev != old.lsn {
			why := fmt.Sprintf("node (base %016x)", oldest.lsn)
			if e := s.rememberNames(ctx, old, prefix, rows, why); e != nil {
				return e
			}
		}
		prev = old.lsn
	}
	return nil
}
