package xfs

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"math/bits"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// The log stores 128-byte dirty portions of metadata buffers. Recognize
// self-contained prefixes only. Never fill omitted ranges from today's disk.
type bufferPrefix struct {
	start, length int64
	body          []byte
}

func logPrefix(regions [][]byte) (bufferPrefix, bool) {
	var b bufferPrefix
	if len(regions) < 2 || len(regions[0]) < 24 {
		return b, false
	}
	h := regions[0]
	if le.Uint16(h) != 0x123c || int(le.Uint16(h[2:])) != len(regions) || le.Uint16(h[4:])&0x7ff != 0 {
		return b, false
	}
	words := int(le.Uint32(h[16:]))
	blocks := int(le.Uint16(h[6:]))
	sector := le.Uint64(h[8:])
	if blocks < 1 || blocks > 128 || words != (blocks*4+31)/32 || len(h) != 20+words*4 || sector > math.MaxInt64/512 {
		return b, false
	}
	// A single, contiguous set of dirty bits starting at bit zero.
	count := 0
	for i := 0; i < words; i++ {
		x := le.Uint32(h[20+i*4:])
		if (count != 32*i && x != 0) || x&(x+1) != 0 {
			return b, false
		}
		count += bits.OnesCount32(x)
	}
	if count == 0 || count > blocks*4 || len(regions) != 2 || len(regions[1]) != count*128 {
		return b, false
	}
	return bufferPrefix{int64(sector) * 512, int64(blocks) * 512, regions[1]}, true
}

type freeImage struct {
	lsn   uint64
	spans []f.Span
}
type loggedPair struct {
	header, leaf bufferPrefix
	invalid      bool
}

// Only a complete single-leaf BNO tree and its AGF in the very same
// transaction can describe the entire group. The transaction CRC protects
// these logged bytes. The on-disk buffer CRC can predate the log update.
func (d *disk) freeImage(id int64, p loggedPair, lsn uint64) (freeImage, bool) {
	var empty freeImage
	h, b := p.header.body, p.leaf.body
	if p.invalid || id < 0 || id >= d.ags || len(h) < 80 || len(b) < 56 || lsn == 0 {
		return empty, false
	}
	size := d.agSize(id)
	origin := id * d.agblocks * d.block
	if p.header.length != d.sector || p.header.start != origin+d.sector || string(h[:4]) != "XAGF" || u32(h, 4) != 1 || int64(u32(h, 8)) != id || int64(u32(h, 12)) != size || u32(h, 28) != 1 || !bytes.Equal(h[64:80], d.meta) {
		return empty, false
	}
	root := int64(u32(h, 16))
	if root <= 0 || root >= size || p.leaf.length != d.block || p.leaf.start != origin+root*d.block {
		return empty, false
	}
	if string(b[:4]) != "AB3B" || u16(b, 4) != 0 || u64(b, 8) != math.MaxUint64 || u64(b, 16) != uint64(p.leaf.start/512) || !bytes.Equal(b[32:48], d.meta) || int64(u32(b, 48)) != id {
		return empty, false
	}
	count := int(u16(b, 6))
	if count > (len(b)-56)/8 || int64(len(b)) > d.block {
		return empty, false
	}
	im := freeImage{lsn: lsn}
	var last, total, longest int64
	for i := 0; i < count; i++ {
		at := 56 + i*8
		start, n := int64(u32(b, at)), int64(u32(b, at+4))
		if start < 1 || start < last || n < 1 || n > size-start || start <= root && root < start+n {
			return empty, false
		}
		w := f.Span{Offset: origin + start*d.block, Length: n * d.block}
		if w.Offset < origin+4*d.sector || !d.external && w.Offset < (d.logstart+d.logblocks)*d.block && w.End() > d.logstart*d.block {
			return empty, false
		}
		total += n
		longest = max(longest, n)
		im.spans = append(im.spans, w)
		last = start + n
	}
	if total != int64(u32(h, 52)) || longest != int64(u32(h, 56)) {
		return empty, false
	}
	return im, true
}

type logSpace struct {
	seen       func(int64, uint64) error
	d          *disk
	q          u.Query
	later      map[int64]freeImage
	count      int
	incomplete bool
}

func (s *logSpace) group(id int64) f.Span {
	return f.Span{Offset: id * s.d.agblocks * s.d.block, Length: s.d.agSize(id) * s.d.block}
}
func (s *logSpace) observe(ctx context.Context, r logRecord, emit func(u.Observation) error) error {
	d := s.d
	pairs := map[int64]loggedPair{}
	// Keep first-seen order for deterministic resource accounting.
	var order []int64
	for _, regions := range r.buffers {
		if len(regions) == 0 {
			clear(s.later)
			s.incomplete = true
			return nil
		}
		h := regions[0]
		if len(h) < 6 {
			clear(s.later)
			s.incomplete = true
			return nil
		}
		kind := le.Uint16(h[4:]) >> 11
		if kind != 4 && kind != 5 {
			continue
		}
		prefix, ok := logPrefix(regions)
		if !ok {
			clear(s.later)
			s.incomplete = true
			return nil
		}
		if kind == 4 && string(prefix.body[:4]) != "AB3B" {
			continue
		}
		if prefix.start/d.block >= d.blocks {
			clear(s.later)
			s.incomplete = true
			return nil
		}
		id := prefix.start / d.block / d.agblocks
		if _, ok := s.q.Clip(s.group(id)); !ok {
			continue
		}
		p, exists := pairs[id]
		if !exists {
			order = append(order, id)
		}
		if kind == 5 {
			p.invalid = p.invalid || p.header.body != nil
			p.header = prefix
		} else {
			p.invalid = p.invalid || p.leaf.body != nil
			p.leaf = prefix
		}
		pairs[id] = p
	}
	for _, id := range order {
		im, ok := d.freeImage(id, pairs[id], r.lsn)
		if !ok {
			delete(s.later, id)
			s.incomplete = true
			continue
		}
		if s.seen != nil {
			if e := s.seen(id, im.lsn); e != nil {
				return e
			}
		}
		s.count += len(im.spans) + 1
		if s.count > 1<<20 {
			return f.ErrBudget
		}
		later, seen := s.later[id]
		s.later[id] = im
		if !seen {
			continue
		}
		if later.lsn <= im.lsn {
			return f.ErrCorrupt
		}
		e := u.DiffFree(ctx, s.group(id), im.spans, later.spans, func(w f.Span, k u.Kind) error {
			piece, ok := s.q.Clip(w)
			if !ok {
				return nil
			}
			return emit(u.Observation{Span: piece, Kind: k, Source: fmt.Sprintf("XFS AG %d BNO log %016x to %016x", id, im.lsn, later.lsn), At: u.Stamp{Timeline: "xlog/" + d.id, Order: later.lsn}, Confirmed: true})
		})
		if e != nil {
			return e
		}
	}
	return nil
}

func (Driver) AllocationHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, e := primary(v)
	if e != nil {
		return f.ErrRange
	}
	g, actual, e := detect(ctx, m)
	if e != nil {
		return e
	}
	if !p.Matched || p.Unsupported != "" || actual != p {
		return f.ErrCorrupt
	}
	d := &disk{geometry: g, m: m, vol: v}
	if m.ID != q.Member {
		return d.rtHistory(ctx, q, emit)
	}
	state := logSpace{d: d, q: q, later: map[int64]freeImage{}}
	var callback error
	hist, e := d.walkLog(ctx, func(record logRecord) error { callback = state.observe(ctx, record, emit); return callback })
	if callback != nil {
		return callback
	}
	if e != nil && !isolated(e) {
		return e
	}
	if state.incomplete || e != nil || len(hist) == 0 && state.count == 0 {
		if err := emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: "incomplete XFS log, missing allocation tree pair or no retained history"}); err != nil {
			return err
		}
	}
	s := &scanner{d: d, hist: hist}
	ix, e := s.claims(ctx)
	if e != nil {
		return e
	}
	return ix.Visit(ctx, m.View.Descriptor(), q.Span, func(_ int, r u.Observation) error {
		r.At.Timeline = "xlog/" + d.id
		return emit(r)
	})
}
