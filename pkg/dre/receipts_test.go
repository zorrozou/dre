package dre

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestReceiptLookup(t *testing.T) {
	ctx := t.Context()
	sha := strings.Repeat("a", 64)
	p, e := summarize(ctx, sampleCheckpoint(), sha)
	if e != nil {
		t.Fatal(e)
	}
	q := ReceiptQuery{SHA256: sha, Limit: 1}
	a, e := p.receipts(ctx, q)
	if e != nil || a.Matched != 2 || a.WholeMatches != 0 || a.CheckedNow || a.Next != 1 || len(a.Rows) != 1 || a.Rows[0].File != "a.bin" || a.Rows[0].Receipts != 2 || a.Rows[0].Written != 5 || a.Rows[0].Whole {
		t.Fatal(a, e)
	}
	q.Offset, q.Snapshot = 1, a.Snapshot
	a, e = p.receipts(ctx, q)
	if e != nil || a.Next != 0 || len(a.Rows) != 1 || a.Rows[0].File != "b.bin" || a.Rows[0].Logical.Offset != 4 {
		t.Fatal(a, e)
	}
	q.Offset = math.MaxInt
	a, e = p.receipts(ctx, q)
	if e != nil || len(a.Rows) != 0 || a.Next != 0 || a.Matched != 2 {
		t.Fatal(a, e)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = p.receipts(cancelCtx, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = QueryReceipts(cancelCtx, "", "", q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, bad := range []ReceiptQuery{{}, {SHA256: sha, Limit: -1}, {SHA256: sha, Limit: 257}, {SHA256: sha, Offset: -1},
		{SHA256: sha, Offset: 1}, {SHA256: sha, Snapshot: "bad"}, {SHA256: sha + " "}} {
		if _, e = QueryReceipts(ctx, "", "", bad); !errors.Is(e, ErrRange) {
			t.Fatalf("%+v %v", bad, e)
		}
	}
}
