package cells

import (
	"bytes"
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"slices"
	"testing"
)

func TestSearchCells(t *testing.T) {
	for _, q := range []Query{{Limit: 1}, {Text: "a"}, {Text: "a", Limit: -1}, {Text: "a", Limit: MaxHits + 1}, {Text: "x\x00", Limit: 1}, {Text: "\xff", Limit: 1}, {Text: string(bytes.Repeat([]byte("x"), MaxText+1)), Limit: 1}} {
		if _, e := New(q); !errors.Is(e, c.ErrRange) {
			t.Fatal("invalid query")
		}
	}
	for _, limit := range []int{1, 7, MaxHits} {
		s, e := New(Query{Text: "字", Contains: true, Limit: limit})
		if e != nil {
			t.Fatal(e)
		}
		a, h, b := s.Tab(false), s.Tab(true), s.Tab(false)
		v := []byte("文字")
		s.Shared(v)
		clear(v)
		s.Shared(v)
		if s.Reference(a, 1, 1, -1) || s.Reference(a, 1, 1, 2) {
			t.Fatal("bad reference")
		}
		for row := 1; row <= 300; row++ {
			s.Inline(b, row, 3, []byte("字"))
			s.Inline(h, row, 1, []byte("字"))
		}
		var want []Hit
		for row := 1; row <= 300; row++ {
			if !s.Reference(a, row, 1, 0) || !s.Reference(a, row, 2, 1) {
				t.Fatal("shared")
			}
			want = append(want, Hit{1, row, 1})
		}
		if _, e = s.Complete("x", 2, 1200); !errors.Is(e, ErrWorkbook) {
			t.Fatal("sheets")
		}
		if _, e = s.Complete("x", 3, 899); !errors.Is(e, ErrWorkbook) {
			t.Fatal("cells")
		}
		r, e := s.Complete("x", 3, 1200)
		if e != nil || r.HiddenSheets != 1 || r.TextCells != 900 || r.Matches != 600 || !r.Truncated || !slices.Equal(r.Hits, want[:limit]) {
			t.Fatal("order", limit, e)
		}
	}
}
