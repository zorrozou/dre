package pages_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type ordered struct {
	f.View
	end int64
}

func (r *ordered) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	if r.end != w.Offset {
		return f.ErrCorrupt
	}
	r.end = w.End()
	return r.View.Read(ctx, w, emit)
}

func TestFormattedPages(t *testing.T) {
	path := os.Getenv("DRE_PAGES")
	if path == "" || os.Getenv("DRE_REMOTE_LAB") != "1" {
		t.Skip("optional isolated volume sample")
	}
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var m struct {
		File, Literal, Name string
		Pos                 int64
		Sizes               []int64
		Wanted              [][2]int64
	}
	if e = json.Unmarshal(data, &m); e != nil {
		t.Fatal(e)
	}
	src, e := os.Open(m.File)
	if e != nil {
		t.Fatal(e)
	}
	defer src.Close()
	info, e := src.Stat()
	if e != nil || !info.Mode().IsRegular() {
		t.Fatal(e)
	}
	v, e := f.ReaderView(m.Name, "test", src, info.Size(), nil)
	if e != nil {
		t.Fatal(e)
	}
	marker, e := hex.DecodeString(m.Literal)
	if e != nil {
		t.Fatal(e)
	}
	view := &ordered{View: v}
	var actual [][2]int64
	plan := f.PagePlan{Marker: marker, Offset: m.Pos, Sizes: m.Sizes, MaxHits: len(m.Wanted)}
	stats, e := f.WalkPages(t.Context(), view, v.Descriptor().Read, plan, func(p f.PageCandidate) error {
		actual = append(actual, [2]int64{p.Offset, p.Length})
		return nil
	})
	if e != nil || view.end != info.Size() || !slices.Equal(actual, m.Wanted) {
		t.Fatal(e, view.end, len(actual), len(m.Wanted))
	}
	for _, s := range stats {
		if s.Missing != 0 || s.Readable != info.Size()/s.Size {
			t.Fatal(s)
		}
	}
}
