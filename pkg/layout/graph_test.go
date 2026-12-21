package layout_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	l "github.com/zorrozou/dre/pkg/layout"
)

func member(t *testing.T, id string, b []byte, n int64) f.View {
	t.Helper()
	v, err := f.ReaderView(id, "v1", bytes.NewReader(b), n, nil)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func TestStripedSubranges(t *testing.T) {
	ctx := context.Background()
	for _, width := range []int{2, 3, 7} {
		data := make([]byte, 512*width*7)
		for i := range data {
			data[i] = byte(i % 251)
		}
		inputs := map[string]f.View{}
		st := l.Layer{Kind: "stripe", ID: "vol", Chunk: 512}
		for k := range width {
			var b []byte
			for row := range 7 {
				at := (row*width + k) * 512
				b = append(b, data[at:at+512]...)
			}
			id := fmt.Sprintf("d%d", k)
			inputs[id] = member(t, id, b, int64(len(b)))
			st.Inputs = append(st.Inputs, id)
		}
		graph := []l.Layer{{ID: "part", Kind: "slice", Inputs: []string{"vol"}, Offset: 137, Length: int64(len(data) - 211)}, st}
		v, descs, e := l.Compose(inputs, graph, "part")
		if e != nil || len(descs) != width+2 {
			t.Fatal(e)
		}
		d := v.Descriptor()
		d.Parents[0] = "mutated"
		descs[width].Parents[0] = "mutated"
		st.Inputs[0] = "mutated"
		if v.Descriptor().Parents[0] != "vol" {
			t.Fatal("descriptor alias")
		}
		end := int(d.Read.End())
		for from := 0; from < end; from += 223 {
			n := min(3191, end-from)
			r, ok, e := f.Exact(ctx, v, int64(from), int64(n))
			if e != nil || !ok || !bytes.Equal(r, data[from+137:from+137+n]) {
				t.Fatal(width, from, n, ok, e)
			}
		}
		var got int64
		err := v.Read(ctx, d.Read, func(p f.Piece) error {
			off := int(p.Offset) + 137
			if p.Offset != got || p.SourceID != fmt.Sprintf("d%d", (off/512)%width) || p.Physical != int64(off/(512*width)*512+off%512) {
				t.Fatal(p.Extent)
			}
			got += p.Length
			return nil
		})
		if err != nil || got != d.Read.Length {
			t.Fatal(got, err)
		}
		if !errors.Is(v.Read(ctx, f.Span{Offset: d.Read.End(), Length: 1}, nil), f.ErrRange) {
			t.Fatal("out of bounds")
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if !errors.Is(v.Read(canceled, d.Read, nil), context.Canceled) {
			t.Fatal("not canceled")
		}
	}
}

func TestRejectBrokenGraphsBeforeIO(t *testing.T) {
	inputs := map[string]f.View{"a": member(t, "a", nil, 1024), "b": member(t, "b", nil, 1024)}
	for _, layer := range []l.Layer{
		{ID: "z", Kind: "linear", Inputs: []string{"a", "a", "b"}},
		{ID: "z", Kind: "linear", Inputs: []string{"a", "b"}, Offset: 1},
		{ID: "z", Kind: "linear", Inputs: []string{"a", "z", "b"}},
		{ID: "z", Kind: "linear", Inputs: []string{"a", "b", "x"}},
		{ID: "z", Kind: "stripe", Inputs: []string{"a", "b"}, Chunk: 513},
		{ID: "z", Kind: "stripe", Inputs: []string{"a", "b"}, Chunk: 2048},
		{ID: "z", Kind: "stripe", Inputs: []string{"a", "b"}, Chunk: 0},
		{ID: "z", Kind: "slice", Inputs: []string{"a"}, Offset: 0, Length: 1},
		{ID: "z", Kind: "guess", Inputs: []string{"a", "b"}},
		{ID: "a", Kind: "linear", Inputs: []string{"a", "b"}},
	} {
		if _, _, err := l.Compose(inputs, []l.Layer{layer}, "z"); err == nil {
			t.Fatal(layer)
		}
	}
	inputs["a"] = member(t, "a", nil, math.MaxInt64)
	if _, _, err := l.Compose(inputs, []l.Layer{{ID: "z", Kind: "linear", Inputs: []string{"a", "b"}}}, "z"); !errors.Is(err, f.ErrRange) {
		t.Fatal(err)
	}
	delete(inputs, "b")
	if _, _, err := l.Compose(inputs, []l.Layer{{ID: "z", Kind: "slice", Inputs: []string{"a"}, Offset: math.MaxInt64 - 5, Length: 6}}, "z"); !errors.Is(err, f.ErrRange) {
		t.Fatal(err)
	}
	id := "a"
	var chain []l.Layer
	for i := 0; i < 36; i++ {
		next := fmt.Sprintf("n%d", i)
		chain = append(chain, l.Layer{ID: next, Kind: "slice", Inputs: []string{id}, Length: 1})
		id = next
	}
	if _, _, err := l.Compose(inputs, chain, id); !errors.Is(err, f.ErrBudget) {
		t.Fatal(err)
	}
}
