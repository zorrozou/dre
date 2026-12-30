package jbd2

import (
	"bytes"
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Uncommitted contains possible contradictions only. None of its tags may
// authorize an object, supply file bytes or enter a committed timeline.
type Uncommitted struct {
	Sequence, Descriptor, EmptySlot, Head uint32
	Earlier                               int
	Blocks                                []Reference
}

// CheckUncommitted accepts only the narrow case of one intact final
// descriptor followed by an entirely empty commit slot. Every earlier
// transaction must be adjacent, complete and uniquely numbered. Other
// unused slots must all be zero. No commit is synthesized.
func CheckUncommitted(ctx context.Context, v f.View, uuid []byte, block int64, blocks uint64) (Uncommitted, error) {
	var out Uncommitted
	_, e := scan(ctx, v, uuid, nil, block, blocks, &out, false)
	if e != nil {
		return Uncommitted{}, e
	}
	if len(out.Blocks) == 0 {
		return Uncommitted{}, f.ErrCorrupt
	}
	return out, nil
}

func (l *log) uncommitted(s []byte, groups map[uint32]*group, order []uint32) (Uncommitted, error) {
	var none Uncommitted
	head := get(s, 88)
	if l.first != 1 || l.last < 7 || int64(l.last)*l.block != l.view.Descriptor().Read.Length || get(s, 64) != 1 || head < 1 || head >= l.last ||
		len(order) < 2 || order[0] != l.sequence-1 {
		return none, f.ErrCorrupt
	}
	slot := head - 1
	if slot == 0 {
		slot = l.last - 1
	}
	last := groups[order[0]]
	if last.bad || len(last.records) != 1 {
		return none, f.ErrCorrupt
	}
	r := last.records[0]
	if r.kind != 1 || len(r.blocks) == 0 || len(r.revoked) != 0 || r.end != slot {
		return none, f.ErrCorrupt
	}
	seen := map[uint64]bool{}
	for _, ref := range r.blocks {
		if seen[ref.Target] {
			return none, f.ErrCorrupt
		}
		seen[ref.Target] = true
	}
	used := make([]bool, l.last)
	before := slot
	claim := func(start, n uint32) bool {
		if start < 1 || start >= l.last || n < 1 || n >= l.last {
			return false
		}
		pos := start
		for j := uint32(0); j < n; j++ {
			if used[pos] || pos == slot {
				return false
			}
			used[pos] = true
			pos = l.next(pos)
		}
		if pos != before {
			return false
		}
		before = start
		return true
	}
	if !claim(r.pos, uint32(len(r.blocks))+1) {
		return none, f.ErrCorrupt
	}
	for i := 1; i < len(order); i++ {
		if e := l.ctx.Err(); e != nil {
			return none, e
		}
		id := order[i]
		tx, ok := assemble(id, groups[id])
		if !ok || id != order[i-1]-1 || l.next(tx.Commit) != before || !claim(tx.Start, tx.LogBlocks) {
			return none, f.ErrCorrupt
		}
	}
	zero := make([]byte, l.block)
	for i := l.first; i < l.last; i++ {
		if used[i] {
			continue
		}
		page, e := l.read(i)
		if e != nil {
			return none, e
		}
		if !bytes.Equal(page, zero) {
			return none, f.ErrCorrupt
		}
	}
	return Uncommitted{Sequence: order[0], Descriptor: r.pos, EmptySlot: slot, Head: head, Earlier: len(order) - 1, Blocks: r.blocks}, nil
}
