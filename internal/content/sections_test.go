package content

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

type malformed struct {
	View
	mode int
}

func (s malformed) Read(ctx context.Context, w c.Span, emit func(Piece) error) error {
	return s.View.Read(ctx, w, func(p Piece) error {
		switch s.mode {
		case 0:
			return nil
		case 1:
			p.Offset++
		case 2:
			p.State = c.Missing
		case 3:
			p.Bytes = p.Bytes[:1]
		case 4:
			_ = emit(p)
			return nil
		}
		return emit(p)
	})
}

func TestProjectionAndBindings(t *testing.T) {
	ctx := context.Background()
	src, _ := NewSource(bytes.NewReader([]byte("abcdefgh")), "media", c.ViewDescriptor{ID: "source", Version: "one", Read: c.Span{Length: 8}}, nil, 8, 0)
	in := map[string]MapMember{"x": {Size: 8, Version: "1", View: src}}
	w := c.Span{Offset: math.MaxInt64 - 5, Length: 5}
	d := c.ViewDescriptor{ID: "mapping", Version: "root", Read: w}
	table := []Section{{Logical: w, Columns: []Column{{Member: "x", Physical: 2, State: c.Data}}}}
	m, e := NewAddressMap(d, in, table)
	if e != nil {
		t.Fatal(e)
	}
	testChange := func() {
		u, e := NewAddressMap(d, in, table)
		if e != nil || m.Descriptor().Version == u.Descriptor().Version {
			t.Fatal(e)
		}
	}
	table[0].Columns[0].Physical = 1
	testChange()
	table[0].Columns[0].Physical = 2
	in["x"] = MapMember{Size: 8, Version: "1"}
	testChange()
	table[0].Columns = nil
	d = m.Descriptor()
	d.Parents[0] = "modified"
	var got c.Run
	e = m.Walk(ctx, w, func(r c.Run) error { got = r; return nil })
	if e != nil || m.Descriptor().Parents[0] != "x" || got.Physical != 2 || got.Member != "x" || src.ReadBytes() != 0 {
		t.Fatal(got, e)
	}
	b, ok, e := Exact(ctx, m, w.Offset, w.Length)
	if e != nil || !ok || string(b) != "cdefg" {
		t.Fatal(string(b), ok, e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if e := m.Read(cancelled, w, func(Piece) error { return nil }); e != context.Canceled {
		t.Fatal(e)
	}
	for i := 0; i <= 4; i++ {
		in["x"] = MapMember{Size: 8, Version: "1", View: malformed{src, i}}
		table[0].Columns = []Column{{Member: "x", Physical: 2, State: c.Data}}
		m, e := NewAddressMap(d, in, table)
		if e != nil {
			t.Fatal(e)
		}
		want := c.ErrCorrupt
		if i == 4 {
			want = c.ErrBusy
		}
		if e = m.Read(ctx, w, func(Piece) error { return c.ErrBusy }); !errors.Is(e, want) {
			t.Fatal(i, e)
		}
	}
}

func TestInvalidTables(t *testing.T) {
	w := c.Span{Length: 5}
	d := c.ViewDescriptor{ID: "map", Version: "root", Read: w}
	in := map[string]MapMember{"x": {Size: 3, Version: "1"}}
	x := Column{Member: "x", State: c.Data}
	for _, s := range [][]Section{
		nil, {{Logical: w}}, {{Logical: w, Columns: []Column{x}}},
		{{Logical: w, Unit: 4, Columns: []Column{x, x}}},
		{{Logical: w, Unit: 5, Columns: []Column{{State: c.Missing, Reason: "lost"}, x}}},
		{{Logical: c.Span{Offset: 1, Length: 4}, Unit: 2, Columns: []Column{x, x}}},
		{{Logical: c.Span{Length: 3}, Columns: []Column{x}}, {Logical: c.Span{Offset: 2, Length: 3}, Columns: []Column{x}}},
		{{Logical: w, Columns: []Column{{State: c.Zero}}}},
		{{Logical: w, Columns: []Column{{State: c.Missing, Reason: "unknown", Member: "x"}}}},
		{{Logical: w, Columns: []Column{{State: c.Rebuilt, Member: "x"}}}},
		{{Logical: w, Unit: math.MaxInt64, Columns: []Column{x, x}}},
		{{Logical: w, Unit: 2, Columns: []Column{x, {State: c.Data, Member: "y"}}}},
	} {
		if _, e := NewAddressMap(d, in, s); e == nil {
			t.Fatal(s)
		}
	}
}

func TestColumnSize(t *testing.T) {
	for n := int64(1); n <= 73; n++ {
		for unit := int64(1); unit <= 13; unit++ {
			for width := int64(2); width <= 9; width++ {
				counts := make([]int64, width)
				for at := int64(0); at < n; at++ {
					counts[at/unit%width]++
				}
				for i, want := range counts {
					if got := columnSize(n, unit, width, int64(i)); got != want {
						t.Fatal(n, unit, width, i, got, want)
					}
				}
			}
		}
	}
}
