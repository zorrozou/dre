package jbd2

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
)

// Active separates the transactions that need replay from the contiguous
// history preceding the start of recovery. Only the first Pending records
// of the newest-first index contribute writes.
type Active struct {
	Index                            Index
	FirstBlock, Start, FirstSequence uint32
	Pending                          int
	Incomplete, Epoch                bool
}

// ActiveLog checks a recovery-required internal log without clearing either
// on-disk header. Only checksum-v3, one registered filesystem and a bounded
// ring are accepted. A failed scan never returns a usable partial prefix.
func ActiveLog(ctx context.Context, v f.View, uuid []byte, bs int64, blocks uint64) (Active, error) {
	return activeLog(ctx, v, uuid, nil, bs, blocks, nil)
}

// ActiveExternal validates an active journal on a separate member. The
// caller verifies the external ext device header and must corroborate
// matching filesystem metadata before applying any of the transactions.
func ActiveExternal(ctx context.Context, v f.View, uuid, owner []byte, bs int64, blocks uint64) (Active, error) {
	if !ownerOK(owner, uuid) {
		return Active{}, ErrOwner
	}
	a, e := activeLog(ctx, v, uuid, owner, bs, blocks, nil)
	if e != nil {
		return Active{}, e
	}
	// Do not infer a shared history across an earlier mount or make an
	// incomplete active suffix selectable on an independent member.
	if a.Pending == 0 || a.Incomplete {
		return Active{}, f.ErrCorrupt
	}
	a.Index.Transactions = a.Index.Transactions[:a.Pending:a.Pending]
	a.Epoch = false
	return a, nil
}

// FastWindow is a half-open interval in journal blocks. Sequence comes
// from the ordinary journal, never from the fast-commit area itself.
type FastWindow struct {
	First, End, Sequence uint32
}

// FastLog validates the ordinary transactions before interpreting any
// ext4-specific records. The separate entry point leaves ActiveLog strict.
func FastLog(ctx context.Context, v f.View, uuid []byte, bs int64, blocks uint64) (Active, FastWindow, error) {
	var window FastWindow
	a, err := activeLog(ctx, v, uuid, nil, bs, blocks, &window)
	if err != nil {
		return Active{}, FastWindow{}, err
	}
	if a.Pending == 0 || a.Incomplete {
		return Active{}, FastWindow{}, f.ErrCorrupt
	}
	window.Sequence = a.FirstSequence + uint32(a.Pending)
	return a, window, nil
}

func activeLog(ctx context.Context, v f.View, uuid, owner []byte, bs int64, blocks uint64, window *FastWindow) (Active, error) {
	if ctx == nil || v == nil || len(uuid) != 16 || bs < 1024 || bs > 65536 || blocks == 0 {
		return Active{}, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return Active{}, e
	}
	l := log{ctx: ctx, view: v, block: bs, size: blocks, uuid: uuid}
	header := logHeader(owner, bs)
	s, e := l.read(header)
	if e != nil {
		return Active{}, e
	}
	if get(s, 0) != magic || get(s, 4) != 4 || int64(get(s, 12)) != bs || !bytes.Equal(s[48:64], uuid) || bytes.Equal(uuid, make([]byte, 16)) {
		return Active{}, f.ErrCorrupt
	}
	if owner != nil && (get(s, 64) != 1 || !bytes.Equal(owner, s[256:272])) {
		return Active{}, ErrOwner
	}
	if get(s, 64) != 1 {
		return Active{}, f.ErrCorrupt
	}
	l.last, l.first, l.sequence = get(s, 16), get(s, 20), get(s, 24)
	flags, start, head := get(s, 40), get(s, 28), get(s, 88)
	if l.first != header+1 || l.last < header+4 || l.last > 131072 || l.last > uint32((1<<30)/bs) || int64(l.last)*bs != v.Descriptor().Read.Length || start >= l.last || head >= l.last || start != 0 && start < l.first || head != 0 && head < l.first {
		return Active{}, f.ErrCorrupt
	}
	if window != nil {
		if flags&32 == 0 || start == 0 {
			return Active{}, ErrUnsupported
		}
		// The ordinary ring wraps *before* s_maxlen - s_num_fc_blks.
		// The FC region starts one slot later. Do not use the separator
		// or access slot s_maxlen, even when the last slot has no tail.
		count := get(s, 84)
		if count == 0 {
			count = 256
		}
		if count < 2 || count > l.last-4 {
			return Active{}, f.ErrCorrupt
		}
		window.End = l.last
		l.last -= count
		window.First = l.last + 1
		if start >= l.last || head >= l.last {
			return Active{}, f.ErrCorrupt
		}
		flags &^= 32
	}
	if get(s, 32) != 0 || get(s, 36) != 0 || get(s, 44) != 0 || flags&16 == 0 || flags&^uint32(19) != 0 || s[80] != 4 {
		return Active{}, ErrUnsupported
	}
	if !checked(s[:1024], 252, math.MaxUint32) {
		return Active{}, f.ErrCorrupt
	}
	l.seed = sum(math.MaxUint32, uuid)
	l.wide = flags&2 != 0
	a, e := l.active(start, head)
	if e != nil {
		return Active{}, e
	}
	return a, nil
}

func (l *log) active(start, head uint32) (Active, error) {
	var none Active
	groups := make(map[uint32]*group)
	var future []uint32
	var inspected uint64
	// Inspect the whole ring: an intact, newer transaction beyond a gap
	// invalidates the proposed recovery boundary.
	for i := l.first; i < l.last; i++ {
		b, e := l.read(i)
		if e != nil {
			return none, e
		}
		if get(b, 0) != magic {
			continue
		}
		id := get(b, 8)
		age := int32(id - l.sequence)
		if age >= int32(l.last) {
			return none, f.ErrCorrupt
		}
		if age < -int32(l.last)-3 {
			continue
		}
		g := groups[id]
		if g == nil {
			g = &group{}
			groups[id] = g
			if age >= 0 {
				future = append(future, id)
			}
		}
		rec, e := l.record(b, i)
		inspected += uint64(1 + len(rec.blocks) + len(rec.revoked))
		if inspected > uint64(l.last)*5 {
			return none, f.ErrBudget
		}
		if e != nil {
			if !errors.Is(e, f.ErrCorrupt) {
				return none, e
			}
			g.bad = true
			// Keep positions of broken control blocks for an explicit torn-tail
			// check. Never interpret their payload or publish them in the index.
			g.records = append(g.records, record{pos: i})
			continue
		}
		g.records = append(g.records, rec)
	}
	a := Active{FirstBlock: l.first, Start: start, FirstSequence: l.sequence}
	if start != 0 && head != 0 && head != start {
		return none, f.ErrCorrupt
	}
	if start == 0 {
		if head == 0 || len(future) != 0 {
			return none, f.ErrCorrupt
		}
		a.Index.Head = head
	} else {
		if len(future) == 0 {
			return none, f.ErrCorrupt
		}
		sort.Slice(future, func(i, j int) bool { return future[i]-l.sequence < future[j]-l.sequence })
		pos, left := start, l.last-l.first
		for i, id := range future {
			if e := l.ctx.Err(); e != nil {
				return none, e
			}
			if id != l.sequence+uint32(i) {
				return none, f.ErrCorrupt
			}
			g := groups[id]
			tx, ok := assemble(id, g)
			if !ok {
				if i == 0 || i != len(future)-1 {
					return none, f.ErrCorrupt
				}
				if e := l.torn(g, pos, id, left); e != nil {
					return none, e
				}
				a.Incomplete = true
				break
			}
			if tx.Start != pos || tx.LogBlocks >= left || tx.LogBlocks == 1 && i == 0 {
				return none, f.ErrCorrupt
			}
			left -= tx.LogBlocks
			pos = l.next(tx.Commit)
			a.Index.Transactions = append(a.Index.Transactions, tx)
		}
		a.Index.Head = pos
		a.Pending = len(a.Index.Transactions)
		slices.Reverse(a.Index.Transactions)
	}
	cursor, e := history.NewRing(uint64(l.first), uint64(l.last), uint64(a.Index.Head))
	if e != nil {
		return none, e
	}
	for _, t := range a.Index.Transactions {
		cursor, e = cursor.Prepend(uint64(t.Start), uint64(t.LogBlocks))
		if e != nil {
			return none, e
		}
	}
	// At most one prior mount boundary is eligible for read-only history.
	// It must meet the saved physical head, and no intervening records may
	// exist. The filesystem reader must corroborate the pre-replay state.
	id := l.sequence - 1
	if start != 0 && head == start && groups[id] == nil && groups[id-1] == nil && groups[id-2] != nil {
		id -= 2
		a.Epoch = true
	}
	prior := len(a.Index.Transactions)
	for ; groups[id] != nil; id-- {
		if e := l.ctx.Err(); e != nil {
			return none, e
		}
		tx, ok := assemble(id, groups[id])
		if !ok {
			break
		}
		prev, e := cursor.Prepend(uint64(tx.Start), uint64(tx.LogBlocks))
		if e != nil {
			break
		}
		a.Index.Transactions = append(a.Index.Transactions, tx)
		cursor = prev
		if tx.LogBlocks > 1 {
			prior = len(a.Index.Transactions)
		}
	}
	a.Index.Transactions = a.Index.Transactions[:prior]
	if prior == a.Pending {
		a.Epoch = false
	}
	if prior == 0 {
		return none, f.ErrCorrupt
	}
	return a, nil
}

// A damaged commit is tolerated only at the exact end of a lone,
// checksum-valid final descriptor. No subsequent control block may exist.
func (l *log) torn(g *group, pos, id, left uint32) error {
	if len(g.records) < 1 || len(g.records) > 2 {
		return f.ErrCorrupt
	}
	var desc record
	var broken uint32
	for _, r := range g.records {
		switch r.kind {
		case 1:
			if desc.kind != 0 {
				return f.ErrCorrupt
			}
			desc = r
		case 0:
			broken = r.pos
		default:
			return f.ErrCorrupt
		}
	}
	if desc.pos != pos || len(desc.blocks) == 0 || uint32(len(desc.blocks))+2 > left {
		return f.ErrCorrupt
	}
	seen := map[uint64]bool{}
	for _, tag := range desc.blocks {
		if seen[tag.Target] {
			return f.ErrCorrupt
		}
		seen[tag.Target] = true
	}
	b, e := l.read(desc.end)
	if e != nil {
		return e
	}
	if broken == 0 {
		if !bytes.Equal(b, make([]byte, len(b))) {
			return f.ErrCorrupt
		}
	} else if desc.end != broken || get(b, 0) != magic || get(b, 4) != 2 || get(b, 8) != id || checked(b, 16, l.seed) {
		return f.ErrCorrupt
	}
	return nil
}
