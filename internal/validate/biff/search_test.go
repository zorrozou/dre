package biff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/iotest"
	"unicode/utf16"

	"github.com/zorrozou/dre/internal/validate/cells"
)

// Encode each character in a separate record, changing compression for
// every unit that can use the shorter form. Split surrogate pairs too.
func continued(label string) []byte {
	units := utf16.Encode([]rune(label))
	var b []byte
	for i, u := range units {
		var h []byte
		if i == 0 {
			h = le.AppendUint32(h, 1)
			h = le.AppendUint32(h, 1)
			h = le.AppendUint16(h, uint16(len(units)))
		}
		if u < 256 {
			h = append(h, 0, byte(u))
		} else {
			h = le.AppendUint16(append(h, 1), u)
		}
		if i == 0 {
			b = rec(sst, h)
		} else {
			b = append(b, rec(more, h)...)
		}
	}
	return b
}

func TestBIFFText(t *testing.T) {
	for _, word := range []string{"A😀", "b", "😀", "a", "A", "a😀b"} {
		data := smallBook()
		q, e := cells.New(cells.Query{Text: word, Limit: 1})
		if e != nil {
			t.Fatal(e)
		}
		stat, ok, e := Inspect(t.Context(), iotest.OneByteReader(bytes.NewReader(data)), int64(len(data)), q)
		if e != nil || !ok {
			t.Fatal(e, stat)
		}
		r, e := q.Complete("xls-biff8", stat.Sheets, stat.Cells)
		if e != nil || r.TextCells != 2 || r.Cells != 4 || r.Truncated {
			t.Fatal(e, r)
		}
		want := 0
		if word == "b" {
			want = 1
		}
		if r.Matches != want || want == 1 && r.Hits[0] != (cells.Hit{Sheet: 1, Row: 1, Column: 2}) {
			t.Fatal(r)
		}
	}
	labels := []string{"a😀", "Aé中🪶文ÿ", "工单甲", "🪐🌌⛵", "\u0081\u00ff", "a\u0301", "年\n月"}
	for _, word := range labels {
		raw := continued(word)
		q, e := cells.New(cells.Query{Text: word, Limit: 1})
		if e != nil {
			t.Fatal(e)
		}
		d := decoder{ctx: t.Context(), size: int64(len(raw)), src: iotest.OneByteReader(bytes.NewReader(raw)), query: q}
		tag, b, ok := d.record()
		if !ok || tag != sst || !d.strings(b) || d.pos != d.size || d.stats.Strings != 1 || !q.Reference(q.Tab(false), 1, 1, 0) {
			t.Fatal("continuation", d.err)
		}
		r, e := q.Complete("xls-biff8", 1, 1)
		if e != nil || r.Matches != 1 || r.TextCells != 1 || !slices.Equal(r.Hits, []cells.Hit{{Sheet: 1, Row: 1, Column: 1}}) {
			t.Fatal("match", e, r)
		}
	}
	stop, cancel := context.WithCancel(t.Context())
	cancel()
	q, _ := cells.New(cells.Query{Text: "a", Limit: 1})
	if _, ok, e := Inspect(stop, bytes.NewReader(nil), 1, q); ok || !errors.Is(e, context.Canceled) {
		t.Fatal("cancel", e)
	}
	fmt.Println("RU04b strings", 6, len(labels), 1)
}

func FuzzBIFFSearch(f *testing.F) {
	base := smallBook()
	f.Add(uint16(0), []byte{9, 8})
	f.Add(uint16(433), []byte{0})
	f.Add(uint16(len(base)-1), []byte{1})
	f.Fuzz(func(t *testing.T, at uint16, edit []byte) {
		data := bytes.Clone(base)
		copy(data[int(at)%len(data):], edit)
		q, _ := cells.New(cells.Query{Text: "😀", Contains: true, Limit: 2})
		a, ok, e := Check(t.Context(), bytes.NewReader(data), int64(len(data)))
		b, valid, err := Inspect(t.Context(), bytes.NewReader(data), int64(len(data)), q)
		if e != nil || err != nil || a != b || ok != valid {
			t.Fatal("query changed acceptance")
		}
		if !ok {
			return
		}
		r, e := q.Complete("xls-biff8", b.Sheets, b.Cells)
		if e != nil || r.Matches > r.TextCells || r.TextCells > b.Cells || len(r.Hits) != min(2, r.Matches) {
			t.Fatal("counts")
		}
		for _, h := range r.Hits {
			if h.Sheet < 1 || h.Sheet > b.Sheets || h.Row < 1 || h.Row > 65536 || h.Column < 1 || h.Column > 256 {
				t.Fatal("coordinates")
			}
		}
	})
}
