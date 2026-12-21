package ext4

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// A journal sequence can wrap. Only compare ranks assigned by the validated
// contiguous transaction chain, newest first, for this particular journal.
func (h *history) stamp(order int) u.Stamp {
	return u.Stamp{Timeline: "jbd2", Order: uint64(len(h.index.Transactions) - order)}
}

// Build once for all historical inodes. A logged target is evidence of a
// later transaction, not proof that ordinary user data was journaled.
func (s *scanner) changes(ctx context.Context, h *history) (*u.Index, error) {
	d := s.d
	var records []u.Observation
	add := func(r u.Observation) error {
		if len(records) >= 1<<19 {
			return f.ErrBudget
		}
		records = append(records, r)
		return nil
	}
	for order, t := range h.index.Transactions {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		label := fmt.Sprintf("JBD2 transaction %d target", t.Sequence)
		for _, ref := range t.Blocks {
			if ref.Target >= uint64(d.blocks) {
				return nil, f.ErrCorrupt
			}
			if e := add(u.Observation{Span: f.Span{Offset: int64(ref.Target) * d.block, Length: d.block}, Kind: u.Written, Source: label, At: h.stamp(order), Confirmed: true}); e != nil {
				return nil, e
			}
		}
	}
	// Compare successive authenticated allocation bitmaps. An already allocated
	// bit in the earliest surviving copy cannot establish a new claim.
	for id, grp := range d.groupsData {
		if grp.invalid || grp.blockMap <= 0 {
			continue
		}
		changes := h.byBlock[uint64(grp.blockMap)]
		if len(changes) < 2 {
			continue
		}
		start := d.first + int64(id)*d.bpg
		n := min(d.bpg, d.blocks-start)
		if n <= 0 {
			return nil, f.ErrCorrupt
		}
		var before []byte
		for i := len(changes) - 1; i >= 0; i-- {
			ch := changes[i]
			if h.blocked(ch.ref.Target, ch.order) {
				before = nil
				continue
			}
			b, _, e := h.read(ctx, ch.ref, d.block)
			if e != nil {
				return nil, e
			}
			if before != nil {
				source := fmt.Sprintf("JBD2 transaction %d group %d bitmap", h.index.Transactions[ch.order].Sequence, id)
				if e = bitmapTransitions(before, b, n, func(at, count int64, k u.Kind) error {
					return add(u.Observation{Span: f.Span{Offset: (start + at) * d.block, Length: count * d.block}, Kind: k, Source: source, At: h.stamp(ch.order), Confirmed: true})
				}); e != nil {
					return nil, e
				}
			}
			before = b
		}
	}
	return u.New(d.member.View.Descriptor(), records)
}

func bitmapTransitions(before, now []byte, blocks int64, emit func(int64, int64, u.Kind) error) error {
	if blocks < 0 || blocks > int64(min(len(before), len(now)))*8 {
		return f.ErrRange
	}
	var pending u.Kind
	var start int64
	flush := func(at int64) error {
		if pending != "" {
			if e := emit(start, at-start, pending); e != nil {
				return e
			}
			pending = ""
		}
		return nil
	}
	for i := int64(0); i < blocks; {
		if i%8 == 0 && before[i/8] == now[i/8] {
			if e := flush(i); e != nil {
				return e
			}
			i += 8
			continue
		}
		mask := byte(1) << (i % 8)
		var kind u.Kind
		if (before[i/8]^now[i/8])&mask != 0 {
			kind = u.Released
			if now[i/8]&mask != 0 {
				kind = u.Claimed
			}
		}
		if kind != pending {
			if e := flush(i); e != nil {
				return e
			}
			start = i
			pending = kind
		}
		i++
	}
	return flush(blocks)
}
