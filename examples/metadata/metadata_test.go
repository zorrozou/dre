package metadata_test

import (
	"bytes"
	"compress/zlib"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A short metadata page straddles two input members. The on-disk header
// supplies the stored length and a maximum, not the exact decoded length.
func TestPage(t *testing.T) {
	var stored bytes.Buffer
	w := zlib.NewWriter(&stored)
	_, e := w.Write([]byte("count|alpha|beta"))
	if e != nil {
		t.Fatal(e)
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	b := stored.Bytes()
	members := []f.Member{}
	unit := f.Unit{Codec: "zlib", DecodedSize: 8192, MinDecoded: 1}
	for i, part := range [][]byte{b[:7], b[7:]} {
		id := []string{"primary", "secondary"}[i]
		n := int64(len(part))
		v, e := f.ReaderView(id, "1", bytes.NewReader(part), n, nil)
		if e != nil {
			t.Fatal(e)
		}
		members = append(members, f.Member{ID: id, Role: "data", Version: "1", Size: n, View: v})
		unit.Inputs = append(unit.Inputs, f.EncodedRange{Member: id, Length: n})
	}
	vol, e := f.NewVolume("sample", "v1", members)
	if e != nil {
		t.Fatal(e)
	}
	reader, e := f.NewPageReader(vol, f.PageLimits{Units: 1, Expansion: 8192, Retain: 65536})
	if e != nil {
		t.Fatal(e)
	}
	page, e := reader.Open(t.Context(), "tree-7", unit, false)
	if e != nil || page.Descriptor().Read.Length != 16 {
		t.Fatal(e)
	}
	body, ok, e := f.Exact(t.Context(), page, 6, 5)
	if e != nil || !ok || string(body) != "alpha" {
		t.Fatal(e)
	}
	if _, ok, e := f.Exact(t.Context(), page, 15, 2); ok || e != nil {
		t.Fatal("past the actual end", e)
	}
	hit, e := reader.Open(t.Context(), "tree-7", unit, false)
	if e != nil {
		t.Fatal(e)
	}
	e = hit.Read(t.Context(), f.Span{Offset: 12, Length: 4}, func(p f.Piece) error {
		if p.State != f.Decoded || p.Decoding.OutputOffset != 12 || len(p.Decoding.Inputs) != 2 || string(p.Bytes) != "beta" {
			t.Fatal(p)
		}
		return nil
	})
	if e != nil || reader.Stats().Hits != 1 {
		t.Fatal(e)
	}
	if _, e := reader.Open(t.Context(), "tree-8", unit, false); e != f.ErrBudget {
		t.Fatal("wrong root reused", e)
	}
}
