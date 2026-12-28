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
	return inspectTail(ctx, v, block, sequence, idx, assume, false)
}

// CheckMissingHead is limited to an explicit salvage request with an
// independent external digest. The normal method never infers a head from
// a sequence number alone.
func CheckMissingHead(ctx context.Context, v f.View, block int64, sequence uint32, idx Index) (Tail, error) {
	return inspectTail(ctx, v, block, sequence, idx, false, true)
}

func inspectTail(ctx context.Context, v f.View, block int64, sequence uint32, idx Index, assume, missing bool) (Tail, error) {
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
	top := idx.Transactions[0]
	inferred := top.Commit%(last-1) + 1
	if top.Commit < 1 || top.Commit >= last || idx.Head != 0 && idx.Head != inferred {
		return Tail{}, f.ErrCorrupt
	}
	delta := sequence - top.Sequence
	switch {
	case missing && delta == 1 && idx.Head == 0:
		return checkUnused(ctx, v, block, idx, "inferred_missing_head", inferred, last)
	case !missing && delta == 1 && idx.Head != 0:
		return Tail{Basis: "anchored", Next: inferred}, nil
	case assume && delta == 2:
		return checkUnused(ctx, v, block, idx, "assumed_clean_unmount", inferred, last)
	default:
		return Tail{}, f.ErrCorrupt
	}
}

func checkUnused(ctx context.Context, v f.View, block int64, idx Index, basis string, inferred, last uint32) (Tail, error) {
	top := idx.Transactions[0]
	next := func(i uint32) uint32 { return i%(last-1) + 1 }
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
	return Tail{Basis: basis, Next: inferred, Empty: empty}, nil
}
