package units_test

import (
	"bytes"
	"encoding/hex"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

// One 80-byte XZ unit split between two volume members. A consumer
// requesting a small slice still relies on the whole verified input.
func TestXZ(t *testing.T) {
	raw, err := hex.DecodeString("fd377a585a0000016922de360200210102000000bcef9e7ce004af00115d0020908476c9740b9d090e1ffd772fd7cc0000000000a1037b9f000129b009000000bdc7398e3e300d8b020000000001595a")
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte("ABCD"), 300)
	check := func(data []byte, cut, gap int, expected error) {
		u := f.Unit{Codec: "xz", MaxWindow: 8192, DecodedSize: 1200}
		var members []f.Member
		for i, name := range []string{"a", "b"} {
			a, b := 0, cut
			if i == 1 {
				a, b = cut, len(data)
			}
			n := int64(b - a)
			var gaps []f.Span
			if gap >= a && gap < b {
				gaps = []f.Span{{Offset: int64(gap - a), Length: 1}}
			}
			view, e := f.ReaderView(name, "1", bytes.NewReader(data[a:b]), n, gaps)
			if e != nil {
				t.Fatal(e)
			}
			members = append(members, f.Member{ID: name, Version: "1", Role: "data", Size: n, View: view})
			u.Inputs = append(u.Inputs, f.EncodedRange{Member: name, Length: n})
		}
		v, e := f.NewVolume("disk", "1", members)
		if e != nil {
			t.Fatal(e)
		}
		pages, e := f.NewPageReader(v, f.PageLimits{Units: 4, Expansion: 4800, Retain: 65536})
		if e != nil {
			t.Fatal(e)
		}
		for range 2 {
			page, e := pages.Open(t.Context(), "dirs", u, false)
			if e != expected {
				t.Fatal(cut, gap, e, expected)
			}
			if e == nil {
				b, ok, e := f.Exact(t.Context(), page, 0, 1200)
				if e != nil || !ok || !bytes.Equal(b, want) {
					t.Fatal(cut, gap, ok, e)
				}
			}
		}
		if expected == nil {
			if pages.Stats().Hits != 1 {
				t.Fatal(pages.Stats())
			}
			smaller := u
			smaller.MaxWindow = 4096
			if _, e := pages.Open(t.Context(), "dirs", smaller, false); e != f.ErrCorrupt {
				t.Fatal(e)
			}
			for _, bad := range []f.Unit{
				{Codec: "xz", Inputs: u.Inputs, DecodedSize: 1200, MaxWindow: 4095},
				{Codec: "xz", Inputs: u.Inputs, DecodedSize: 1200, MaxWindow: 1 << 21},
				{Codec: "xz", Inputs: u.Inputs, DecodedSize: 1200, Align: 16},
				{Codec: "xz", Inputs: u.Inputs, DecodedSize: 1200, PrefixAlign: 16},
			} {
				if _, e := pages.Open(t.Context(), "dirs", bad, false); e != f.ErrRange {
					t.Fatal(e)
				}
			}
		} else if pages.Stats().Entries != 0 {
			t.Fatal("failed unit cached")
		}
		w := f.Span{Length: 17}
		u.Skip = 71
		view, e := v.MapObject("piece", f.Object{Status: f.Live, Size: w.Length, Runs: []f.Run{{Span: w, State: f.Decoded, Unit: &u}}})
		if e != nil {
			t.Fatal(e)
		}
		tr, e := layout.Trace(t.Context(), view, w)
		if e != nil || len(tr.Evidence) != 1 {
			t.Fatal(tr, e)
		}
		if expected != nil {
			if tr.Missing != w.Length || tr.Decoded != 0 {
				t.Fatal(tr)
			}
			return
		}
		p := tr.Evidence[0].Decoding
		if p == nil || p.Codec != "xz" || p.OutputOffset != 71 || p.EncodedSize != int64(len(raw)) || len(p.Inputs) != 2 {
			t.Fatal(tr)
		}
		b, ok, e := f.Exact(t.Context(), view, 0, w.Length)
		if e != nil || !ok || !bytes.Equal(b, want[71:88]) {
			t.Fatal(cut, gap, e)
		}
	}
	for split := 1; split < len(raw); split++ {
		check(raw, split, -1, nil)
	}
	for gap := range raw {
		check(raw, 37, gap, f.ErrGap)
	}
	for i := range raw {
		if i == 29 {
			continue
		} // an alternate encoding with the same output
		b := bytes.Clone(raw)
		b[i] ^= 1
		check(b, 37, -1, f.ErrCorrupt)
	}
	check(append(bytes.Clone(raw), 0), 37, -1, f.ErrCorrupt)
	check(append(bytes.Clone(raw), raw...), 37, -1, f.ErrCorrupt)
}
