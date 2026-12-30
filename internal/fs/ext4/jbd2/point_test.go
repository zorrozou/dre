package jbd2

import (
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"math"
	"testing"
)

func TestThrough(t *testing.T) {
	a := Active{Start: 8, FirstSequence: math.MaxUint32, Pending: 3, Epoch: true, Index: Index{Head: 6, Transactions: []Transaction{
		{Sequence: 1, Start: 4}, {Sequence: 0, Start: 2}, {Sequence: math.MaxUint32, Start: 8}, {Sequence: math.MaxUint32 - 3, Start: 7},
	}}}
	for i, seq := range []uint32{1, 0, math.MaxUint32} {
		b, later, e := a.Through(seq)
		if e != nil || b.Index.Head != uint32(6-2*i) || b.Pending != 3-i || !b.Epoch || b.Start != 8 || len(b.Index.Transactions) != 4-i || len(later) != i || cap(later) != i ||
			b.Index.Transactions[0].Sequence != seq || b.Index.Transactions[b.Pending].Sequence != math.MaxUint32-3 || i != 0 && later[0].Sequence != 1 {
			t.Fatal(b, later, e)
		}
	}
	for _, seq := range []uint32{math.MaxUint32 - 3, math.MaxUint32 - 1, 2, 1 << 31} {
		b, later, e := a.Through(seq)
		if !errors.Is(e, f.ErrRange) || len(b.Index.Transactions) != 0 || later != nil {
			t.Fatal(b, later, e)
		}
	}
	for _, alter := range []func(*Active){
		func(b *Active) { b.Pending = 0 }, func(b *Active) { b.Pending = -1 }, func(b *Active) { b.Pending = 5 }, func(b *Active) { b.Start = 0 },
		func(b *Active) { b.Incomplete = true }, func(b *Active) { b.FirstSequence-- },
	} {
		b := a
		alter(&b)
		if view, later, e := b.Through(0); e == nil || len(view.Index.Transactions) != 0 || later != nil {
			t.Fatal(view, later, e)
		}
	}
	if a.Index.Head != 6 || a.Pending != 3 || len(a.Index.Transactions) != 4 {
		t.Fatal("input changed")
	}
}

func FuzzReplayPoint(fz *testing.F) {
	fz.Add(uint32(math.MaxUint32-1), byte(3), byte(1))
	fz.Add(uint32(0), byte(1), byte(0))
	fz.Add(uint32(math.MaxUint32), byte(32), byte(31))
	fz.Fuzz(func(t *testing.T, first uint32, count, pick byte) {
		n := int(count%64) + 1
		a := Active{Start: 1, FirstSequence: first, Pending: n, Index: Index{Head: uint32(n*2 + 1)}}
		for i := n - 1; i >= 0; i-- {
			a.Index.Transactions = append(a.Index.Transactions, Transaction{Sequence: first + uint32(i), Start: uint32(1 + 2*i)})
		}
		b, later, e := a.Through(first + uint32(pick))
		if int(pick) >= n {
			if e == nil || len(b.Index.Transactions) != 0 || later != nil {
				t.Fatal("non-member")
			}
			return
		}
		if e != nil || b.Pending != int(pick)+1 || b.Index.Head != uint32(3+2*int(pick)) || len(later) != n-b.Pending || len(b.Index.Transactions) != b.Pending {
			t.Fatal(b, e)
		}
		for i, tx := range b.Index.Transactions {
			if tx.Sequence != first+uint32(pick)-uint32(i) {
				t.Fatal("prefix order")
			}
		}
		for i, tx := range later {
			if tx.Sequence != first+uint32(n-1-i) {
				t.Fatal("suffix order")
			}
		}
	})
}
