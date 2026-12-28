package jbd2

import (
	"bytes"
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Tail struct {
	Basis       string
	Next, Empty uint32
}

// CheckClosedTail is for an already validated, single-user internal log
// with first=1 and no pending replay. An unmount can leave a sequence gap
// of two. That observation does not prove an unmount. Require an explicit
// opt-in and verify every unused slot rather than inferring its contents.
func CheckClosedTail(ctx context.Context, v f.View, block int64, sequence uint32, idx Index, assume bool) (Tail, error) {
	if e := ctx.Err(); e != nil {
		return Tail{}, e
	}
	if v == nil || block < 1024 || block > 65536 || block&(block-1) != 0 || idx.Barrier != "" || idx.Rejected != 0 || len(idx.Transactions) == 0 {
		return Tail{}, f.ErrCorrupt
	}
	n := v.Descriptor().Read.Length
	if n < 3*block || n%block != 0 || n/block > 131072 {
		return Tail{}, f.ErrCorrupt
	}
	last := uint32(n / block)
	next := func(i uint32) uint32 {
		if i == last-1 {
			return 1
		}
		return i + 1
	}
	top := idx.Transactions[0]
	inferred := next(top.Commit)
	if top.Commit < 1 || top.Commit >= last || idx.Head != 0 && idx.Head != inferred {
		return Tail{}, f.ErrCorrupt
	}
	delta := sequence - top.Sequence
	if delta == 1 && idx.Head != 0 {
		return Tail{Basis: "anchored", Next: inferred}, nil
	}
	if !assume || delta != 2 {
		return Tail{}, f.ErrCorrupt
	}
	used := make([]bool, last)
	after := inferred
	for i, t := range idx.Transactions {
		if e := ctx.Err(); e != nil {
			return Tail{}, e
		}
		if t.Start == 0 || t.Start >= last || t.Commit == 0 || t.Commit >= last || t.LogBlocks == 0 || t.LogBlocks >= last ||
			t.Sequence != top.Sequence-uint32(i) || next(t.Commit) != after {
			return Tail{}, f.ErrCorrupt
		}
		at := t.Start
		for j := uint32(0); j < t.LogBlocks; j++ {
			if used[at] {
				return Tail{}, f.ErrCorrupt
			}
			used[at] = true
			at = next(at)
		}
		if at != after {
			return Tail{}, f.ErrCorrupt
		}
		after = t.Start
	}
	zero := make([]byte, block)
	var empty uint32
	for i := uint32(1); i < last; i++ {
		if used[i] {
			continue
		}
		if e := ctx.Err(); e != nil {
			return Tail{}, e
		}
		b, ok, e := f.Exact(ctx, v, int64(i)*block, block)
		if e != nil {
			return Tail{}, e
		}
		if !ok || !bytes.Equal(zero, b) {
			return Tail{}, f.ErrCorrupt
		}
		empty++
	}
	if empty == 0 {
		return Tail{}, f.ErrCorrupt
	}
	return Tail{Basis: "assumed_clean_unmount", Next: inferred, Empty: empty}, nil
}
