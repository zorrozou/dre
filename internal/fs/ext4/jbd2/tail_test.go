package jbd2_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestClosedTail(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"normal", "anchored"}, {"prefer-anchor", "anchored"}, {"strict", ""}, {"no-head", ""},
		{"opt-in", "assumed_clean_unmount"}, {"headless", "assumed_clean_unmount"},
		{"gap", ""}, {"barrier", ""}, {"rejected", ""}, {"wrong-position", ""}, {"short", ""},
		{"hole", ""}, {"reuse", ""}, {"garbage", ""}, {"missing", ""}, {"sequence", ""}, {"stale", ""},
		{"no-unused", ""}, {"no-tx", ""}, {"cancel", ""}, {"invalid-block", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := fixture()
			pin(b, 5)
			idx := scan(t, b)
			seq, assume := uint32(2), true
			block := int64(bs)
			var gaps []f.Span
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tc.name {
			case "normal":
				seq, assume = 1, false
			case "prefer-anchor":
				seq = 1
			case "strict":
				assume = false
			case "no-head":
				idx.Head, seq = 0, 1
			case "headless":
				idx.Head = 0
			case "gap":
				idx.Transactions[1].Commit = 1
			case "barrier":
				idx.Barrier = "other"
			case "rejected":
				idx.Rejected = 1
			case "wrong-position":
				idx.Head = 6
			case "short":
				idx.Transactions[1].LogBlocks = 2
			case "hole":
				idx.Transactions[0].Start = 0
			case "reuse":
				idx.Transactions = append(idx.Transactions, jbd2.Transaction{Start: 4, Commit: 6, LogBlocks: 3, Sequence: 0xfffffffe})
			case "garbage":
				b[6*bs+12] = 1
			case "missing":
				gaps = []f.Span{{Offset: 6*bs + 14, Length: 1}}
			case "sequence":
				idx.Transactions[1].Sequence = 3
			case "stale":
				seq = 3
			case "no-unused":
				idx.Transactions = append(idx.Transactions, jbd2.Transaction{Start: 5, Commit: 6, LogBlocks: 2, Sequence: 0xfffffffe})
			case "no-tx":
				idx.Transactions = nil
			case "cancel":
				cancel()
			case "invalid-block":
				block = 2047
			}
			v, e := f.ReaderView("test", "v1", bytes.NewReader(b), int64(len(b)), gaps)
			if e != nil {
				t.Fatal(e)
			}
			got, e := jbd2.CheckClosedTail(ctx, v, block, seq, idx, assume)
			if tc.name == "cancel" && !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if (e == nil) != (tc.want != "") || got.Basis != tc.want || e == nil && got.Next != 5 ||
				tc.want == "assumed_clean_unmount" && got.Empty != 2 || e != nil && got != (jbd2.Tail{}) {
				t.Fatal(got, e)
			}
		})
	}
}

// Two sequential transactions straddle both the physical wrap and uint32
// sequence zero. Mutate their decoded metadata independently of the disk
// reader, including offsets far outside a real journal.
func FuzzClosedTail(fz *testing.F) {
	fz.Add([]byte{5, 0, 2, 3, 4, 2, 7, 2, 3, 0, 0, 0, 0, 0})
	fz.Add([]byte{0, 1, 2, 3, 4, 2, 7, 2, 3, 0, 0, 0, 0, 0})
	fz.Add([]byte{5, 0, 1, 3, 4, 2, 7, 2, 3, 1, 0, 0, 0, 0})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 14 {
			return
		}
		data := make([]byte, 8*bs)
		data[5*bs] = b[9]
		data[6*bs] = b[10]
		v, e := f.ReaderView("test", "v1", bytes.NewReader(data), int64(len(data)), nil)
		if e != nil {
			t.Fatal(e)
		}
		seq := uint32(b[11])
		if len(b) >= 18 {
			seq = order.Uint32(b[14:])
		}
		u := func(i int) uint32 {
			if b[i]&128 == 0 {
				return uint32(b[i])
			}
			return ^uint32(b[i])
		}
		idx := jbd2.Index{Head: u(0), Rejected: int(b[12]), Transactions: []jbd2.Transaction{
			{Sequence: seq, Start: u(3), Commit: u(4), LogBlocks: u(5)},
			{Sequence: seq - 1 + u(13), Start: u(6), Commit: u(7), LogBlocks: u(8)},
		}}
		assume := b[1]&1 == 0
		tail, e := jbd2.CheckClosedTail(t.Context(), v, bs, seq+u(2), idx, assume)
		other, err := jbd2.CheckMissingHead(t.Context(), v, bs, seq+u(2), idx)
		if err == nil && (idx.Head != 0 || b[2] != 1 || other.Empty == 0 || other.Basis != "inferred_missing_head" || e == nil) {
			t.Fatal(other, tail)
		}
		if err != nil && other != (jbd2.Tail{}) {
			t.Fatal(other)
		}
		if e != nil {
			if tail != (jbd2.Tail{}) {
				t.Fatal(tail)
			}
			return
		}
		if tail.Next < 1 || tail.Next >= 8 || idx.Head != 0 && idx.Head != tail.Next || idx.Rejected != 0 {
			t.Fatal(tail)
		}
		switch tail.Basis {
		case "anchored":
			if idx.Head == 0 || b[2] != 1 || tail.Empty != 0 {
				t.Fatal(tail)
			}
		case "assumed_clean_unmount":
			if !assume || b[2] != 2 || tail.Empty == 0 || tail.Empty+u(5)+u(8) != 7 || b[13] != 0 {
				t.Fatal(tail)
			}
			// Independently derive the unused circular interval.
			at := tail.Next
			for i := uint32(0); i < tail.Empty; i++ {
				if data[at*bs] != 0 {
					t.Fatal("nonzero unused slot")
				}
				at = at%7 + 1
			}
			if at != u(6) {
				t.Fatal("gap")
			}
		default:
			t.Fatal(tail)
		}
	})
}
