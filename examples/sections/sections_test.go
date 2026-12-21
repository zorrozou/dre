// Package sections demonstrates a filesystem with two independent chunk
// layouts. This is a mapping example, not a filesystem format driver.
package sections_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Logical addresses start at 4096. Two stripes in the first chunk are
// followed by a known zero, a shared extent, and an incomplete final row.
func Example() {
	left, _ := f.ReaderView("disk-a", "v1", bytes.NewReader([]byte("..ABEFuv")), 8, nil)
	right, _ := f.ReaderView("disk-b", "v1", bytes.NewReader([]byte(".CDGHwx")), 7, nil)
	vol, _ := f.NewVolume("demo", "root-1", []f.Member{
		{ID: "one", Role: "data", Version: "v1", Size: 8, View: left},
		{ID: "two", Role: "data", Version: "v1", Size: 7, View: right},
	})
	logical := f.Span{Offset: 4096, Length: 15}
	m, err := vol.MapSections("chunk-tree", logical, []f.Section{
		{Logical: f.Span{Offset: 4096, Length: 8}, Unit: 2, Columns: []f.Column{
			{State: f.Data, Member: "one", Physical: 2}, {State: f.Data, Member: "two", Physical: 1}}},
		{Logical: f.Span{Offset: 4104, Length: 2}, Columns: []f.Column{{State: f.Zero, Reason: "sparse file"}}},
		{Logical: f.Span{Offset: 4106, Length: 2}, Columns: []f.Column{{State: f.Data, Member: "one", Physical: 2}}},
		{Logical: f.Span{Offset: 4108, Length: 3}, Unit: 1, Columns: []f.Column{
			{State: f.Data, Member: "two", Physical: 5}, {State: f.Data, Member: "one", Physical: 6}}},
	})
	if err != nil {
		panic(err)
	}
	// Translate only the desired subrange for a candidate file. Walk describes
	// addresses. The dependent views still decide which bytes are readable.
	ctx := context.Background()
	want := f.Span{Offset: 4099, Length: 12}
	var runs []f.Run
	err = m.Walk(ctx, want, func(r f.Run) error {
		r.Offset -= want.Offset
		runs = append(runs, r)
		return nil
	})
	if err != nil {
		panic(err)
	}
	file, err := vol.Map("file", want.Length, runs)
	if err != nil {
		panic(err)
	}
	b, ok, err := f.Exact(ctx, file, 0, want.Length)
	if err != nil || !ok {
		panic("incomplete")
	}
	fmt.Printf("%q\n", b)
	// Output:
	// "DEFGH\x00\x00ABwux"
}

func TestGapAndMissingSlot(t *testing.T) {
	src, _ := f.ReaderView("media", "v", bytes.NewReader([]byte("abcdef")), 6, []f.Span{{Offset: 2, Length: 1}})
	v, _ := f.NewVolume("multi", "root", []f.Member{
		{ID: "a", Role: "data", Version: "1", Size: 6, View: src},
		{ID: "b", Role: "data", Version: "1", Size: 6},
	})
	logical := f.Span{Offset: 1025, Length: 12}
	m, e := v.MapSections("striped", logical, []f.Section{{Logical: logical, Unit: 2, Columns: []f.Column{{Member: "a", State: f.Data}, {Member: "b", State: f.Data}}}})
	if e != nil {
		t.Fatal(e)
	}
	for i := int64(0); i < 12; i++ {
		for n := int64(1); n <= 12-i; n++ {
			w := f.Span{Offset: 1025 + i, Length: n}
			b := make([]byte, 0, n)
			err := m.Read(context.Background(), w, func(p f.Piece) error {
				if p.Offset != w.Offset+int64(len(b)) {
					t.Fatal(p)
				}
				if p.State == f.Missing {
					if len(p.Bytes) != 0 || p.Reason == "" {
						t.Fatal(p)
					}
					b = append(b, bytes.Repeat([]byte{'?'}, int(p.Length))...)
				} else {
					if p.SourceID != "media" || p.State != f.Data {
						t.Fatal(p)
					}
					b = append(b, p.Bytes...)
				}
				return nil
			})
			if err != nil || string(b) != "ab???d??ef??"[i:i+n] {
				t.Fatal(w, string(b), err)
			}
		}
	}
}
