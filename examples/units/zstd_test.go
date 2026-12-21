package units_test

import (
	"bytes"
	"encoding/hex"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

// An extent stores a checksummed Zstandard frame padded to the next
// 16-byte boundary. A request for bytes 17..23 needs both members.
func TestZstandard(t *testing.T) {
	src, err := hex.DecodeString("28b52ffd2478550000186162630100d2d40d01e599dbf8")
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte("abc"), 40)
	padded := make([]byte, 32)
	copy(padded, src)
	for cut := 1; cut < len(padded); cut++ {
		for fail := -3; fail < len(padded); fail++ {
			data := bytes.Clone(padded)
			var expected error
			switch fail {
			case -3:
				data[len(src)-1] ^= 1
				expected = f.ErrCorrupt
			case -2:
				data[len(data)-1] = 1
				expected = f.ErrCorrupt
			case -1:
			default:
				expected = f.ErrGap
			}
			unit := f.Unit{Codec: "zstd", Align: 16, DecodedSize: 120}
			var members []f.Member
			for i, name := range []string{"first", "second"} {
				a, b := []int{0, cut, len(data)}[i], []int{0, cut, len(data)}[i+1]
				n := int64(b - a)
				var gaps []f.Span
				if a <= fail && fail < b {
					gaps = []f.Span{{Offset: int64(fail - a), Length: 1}}
				}
				view, e := f.ReaderView(name, "v", bytes.NewReader(data[a:b]), n, gaps)
				if e != nil {
					t.Fatal(e)
				}
				members = append(members, f.Member{ID: name, Version: "v", Role: "data", Size: n, View: view})
				unit.Inputs = append(unit.Inputs, f.EncodedRange{Member: name, Length: n})
			}
			v, e := f.NewVolume("test", "v", members)
			if e != nil {
				t.Fatal(e)
			}
			pages, e := f.NewPageReader(v, f.PageLimits{Units: 2, Expansion: 240, Retain: 65536})
			if e != nil {
				t.Fatal(e)
			}
			for range 2 {
				page, e := pages.Open(t.Context(), "index", unit, false)
				if e != expected {
					t.Fatal(cut, fail, e)
				}
				if e == nil {
					got, ok, e := f.Exact(t.Context(), page, 0, 120)
					if e != nil || !ok || !bytes.Equal(got, want) {
						t.Fatal(got, ok, e)
					}
				}
			}
			stats := pages.Stats()
			if (expected == nil && stats.Hits != 1) || (expected != nil && (stats.Entries != 0 || stats.Reserved != 240)) {
				t.Fatal(stats)
			}
			unit.Skip = 17
			w := f.Span{Length: 7}
			view, e := v.MapObject("file", f.Object{Status: f.Live, Size: 7, Runs: []f.Run{{Span: w, State: f.Decoded, Unit: &unit}}})
			if e != nil {
				t.Fatal(cut, fail, e)
			}
			trace, e := layout.Trace(t.Context(), view, w)
			if e != nil || len(trace.Evidence) != 1 {
				t.Fatal(e, trace)
			}
			if expected != nil {
				if trace.Missing != 7 || trace.Decoded != 0 {
					t.Fatal(trace)
				}
				continue
			}
			got, ok, e := f.Exact(t.Context(), view, 0, 7)
			proof := trace.Evidence[0].Decoding
			if e != nil || !ok || !bytes.Equal(got, want[17:24]) || proof == nil || proof.Codec != "zstd" || proof.OutputOffset != 17 || proof.Padding != int64(len(data)-len(src)) || len(proof.Inputs) != 2 {
				t.Fatal(trace, got, ok, e)
			}
		}
	}
}

// Window policy is part of the page cache key, even if every other
// input and the requested scope are unchanged.
func TestZstdWindowPolicy(t *testing.T) {
	src, e := hex.DecodeString("28b52ffd0438550000186162630100d2d40d01e599dbf8")
	if e != nil {
		t.Fatal(e)
	}
	n := int64(len(src))
	view, e := f.ReaderView("data", "v", bytes.NewReader(src), n, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("root", "v", []f.Member{{ID: "data", Role: "data", Version: "v", Size: n, View: view}})
	if e != nil {
		t.Fatal(e)
	}
	pages, e := f.NewPageReader(v, f.PageLimits{Units: 2, Expansion: 240, Retain: 65536})
	if e != nil {
		t.Fatal(e)
	}
	u := f.Unit{Codec: "zstd", MaxWindow: 128 << 10, DecodedSize: 120, Inputs: []f.EncodedRange{{Member: "data", Length: n}}}
	if _, e := pages.Open(t.Context(), "tree", u, false); e != nil {
		t.Fatal(e)
	}
	u.MaxWindow--
	if p, e := pages.Open(t.Context(), "tree", u, false); e != f.ErrCorrupt || p != nil {
		t.Fatal(p, e)
	}
	u.MaxWindow++
	if _, e := pages.Open(t.Context(), "tree", u, false); e != nil || pages.Stats().Hits != 1 {
		t.Fatal(pages.Stats(), e)
	}
}

// EROFS aligns the end of each stream. PrefixAlign bounds the search
// for the first nonzero byte. Padding is part of the input evidence.
func TestZstdLeadingFill(t *testing.T) {
	raw, e := hex.DecodeString("28b52ffd2478550000186162630100d2d40d01e599dbf8")
	if e != nil {
		t.Fatal(e)
	}
	for _, prefix := range []int{9, 25} {
		data := append(make([]byte, prefix), raw...)
		n := int64(len(data))
		view, e := f.ReaderView("data", "v", bytes.NewReader(data), n, nil)
		if e != nil {
			t.Fatal(e)
		}
		v, e := f.NewVolume("test", "v", []f.Member{{ID: "data", Role: "data", Version: "v", Size: n, View: view}})
		if e != nil {
			t.Fatal(e)
		}
		pages, e := f.NewPageReader(v, f.PageLimits{Units: 2, Expansion: 240, Retain: 65536})
		if e != nil {
			t.Fatal(e)
		}
		unit := f.Unit{Codec: "zstd", DecodedSize: 120, PrefixAlign: 16, Inputs: []f.EncodedRange{{Member: "data", Length: n}}}
		page, e := pages.Open(t.Context(), "idx", unit, false)
		if prefix >= 16 {
			if e != f.ErrCorrupt || page != nil {
				t.Fatal(e)
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		proof, e := layout.Trace(t.Context(), page, f.Span{Length: 120})
		if e != nil || len(proof.Evidence) != 1 {
			t.Fatal(e, proof)
		}
		d := proof.Evidence[0].Decoding
		if d == nil || d.PrefixPadding != int64(prefix) || d.EncodedSize != n || d.Padding != 0 {
			t.Fatal(d)
		}
		unit.Align = 16
		if _, e := pages.Open(t.Context(), "idx", unit, false); e != f.ErrRange {
			t.Fatal(e)
		}
	}
}
