package audit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/pkg/filecheck"
)

func TestWorkbookBatchSelection(t *testing.T) {
	q := &c.Request{MaxRecord: 11, Drivers: []string{"zip"}}
	good := c.Report{}
	for i, id := range []string{"first", "second", "third"} {
		x := c.Candidate{ID: id, Driver: "zip", Region: c.Span{Offset: int64(i * 100), Length: 11}, Grade: "verified", Disposition: "complete", Readable: 11}
		h := strings.Repeat("b", 64)
		if i == 1 {
			h = strings.Repeat("c", 64)
		}
		r := c.Receipt{CandidateID: id, File: id + ".bin", Logical: c.Span{Length: 11}, SHA256: h, Verified: true}
		good.Candidates = append(good.Candidates, x)
		good.Receipts = append(good.Receipts, r)
	}
	ids := []string{"third", "second", "first"}
	b := workbookBatch{q: q, ids: ids}
	picked, e := b.pick(t.Context(), &good, 33)
	if e != nil || len(picked) != 3 || len(picked[2]) != 11 || len(picked[1]) != 11 || picked[0] != nil || b.total != 33 || len(b.data) != 2 || len(b.groups) != 2 || strings.Join(b.groups[0].CandidateIDs, "/") != "third/first" {
		t.Fatal(b, e)
	}
	cases := []struct {
		ids   []string
		limit int64
		err   error
	}{
		{nil, 33, c.ErrRange}, {make([]string, 65), 33, c.ErrRange}, {ids, 32, c.ErrBudget}, {[]string{"first", "first"}, 33, c.ErrGrant},
		{[]string{"first", "absent"}, 33, c.ErrGrant}, {[]string{"first", "../second"}, 33, c.ErrGrant},
	}
	for _, tc := range cases {
		check := workbookBatch{q: q, ids: tc.ids}
		m, err := check.pick(t.Context(), &good, tc.limit)
		if !errors.Is(err, tc.err) || m != nil || len(check.data) != 0 || check.total != 0 {
			t.Fatal(tc, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if m, err := resolveWorkbooks(ctx, &good, q, ids, 11, 33); !errors.Is(err, context.Canceled) || m != nil {
		t.Fatal(err)
	}
	if m, err := resolveWorkbooks(t.Context(), &good, q, ids, 10, 33); !errors.Is(err, c.ErrBudget) || m != nil {
		t.Fatal(err)
	}
	good.Receipts[0].AssumedZero = 1
	if m, err := resolveWorkbooks(t.Context(), &good, q, ids, 11, 33); !errors.Is(err, c.ErrCorrupt) || m != nil {
		t.Fatal(err)
	}
	good.Receipts[0].AssumedZero = 0
	good.Candidates[0].PrefixLimit = &c.PrefixLimit{}
	if m, err := resolveWorkbooks(t.Context(), &good, q, ids, 11, 33); !errors.Is(err, c.ErrGrant) || m != nil {
		t.Fatal(err)
	}
	fmt.Println("RU04d selection", len(picked), len(b.data), len(cases), 4)
}

func TestWorkbookBatchMeter(t *testing.T) {
	q := filecheck.WorkbookQuery{Text: "word", Limit: 1}
	for _, b := range []*filecheck.WorkbookBudget{nil, {Remaining: -1}, {Remaining: filecheck.MaxWorkbookBytes + 1}} {
		if r, e := b.Search(t.Context(), nil, q); !errors.Is(e, c.ErrRange) || r.Bytes != 0 {
			t.Fatal(r, e)
		}
	}
	b := filecheck.WorkbookBudget{Remaining: 8}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r, e := b.Search(ctx, nil, q); !errors.Is(e, context.Canceled) || r.Bytes != 0 || b.Remaining != 8 {
		t.Fatal(r, e)
	}
	if r, e := b.Search(t.Context(), []byte("unknown"), q); !errors.Is(e, filecheck.ErrWorkbook) || r.Bytes != 0 || b.Remaining != 8 {
		t.Fatal(r, e)
	}
	if r, e := filecheck.SearchWorkbookBounded(t.Context(), nil, q, 0); !errors.Is(e, c.ErrRange) || r.Bytes != 0 {
		t.Fatal(r, e)
	}
	fmt.Println("RU04d meter", 3, 3)
}
