package units_test

import (
	"bytes"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The same bytes can be interpreted as leading padding only if the
// container explicitly says so. Plain DEFLATE may start with a zero.
func TestDeflate(t *testing.T) {
	for _, tc := range []struct {
		raw       []byte
		alignment int64
		ok        bool
	}{
		{[]byte{75, 76, 74, 6, 0}, 0, true},
		{[]byte{0, 0, 0, 75, 76, 74, 6, 0}, 8, true},
		{[]byte{0, 0, 0, 75, 76, 74, 6, 0}, 0, false},
		{[]byte{75, 76, 74, 6, 0, 0}, 0, false},
		{[]byte{0, 3, 0, 252, 255, 97, 98, 99, 1, 0, 0, 255, 255}, 0, true},
	} {
		n := int64(len(tc.raw))
		m, e := f.ReaderView("disk", "v", bytes.NewReader(tc.raw), n, nil)
		if e != nil {
			t.Fatal(e)
		}
		v, e := f.NewVolume("vol", "v", []f.Member{{ID: "disk", Role: "data", Size: n, Version: "v", View: m}})
		if e != nil {
			t.Fatal(e)
		}
		page, e := f.NewPageReader(v, f.PageLimits{Units: 1, Expansion: 3, Retain: 1 << 16})
		if e != nil {
			t.Fatal(e)
		}
		unit := f.Unit{Codec: "deflate", DecodedSize: 3, PrefixAlign: tc.alignment, Inputs: []f.EncodedRange{{Member: "disk", Length: n}}}
		data, e := page.Open(t.Context(), "index", unit, false)
		if !tc.ok {
			if e != f.ErrCorrupt || data != nil {
				t.Fatal(e)
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		b, ok, e := f.Exact(t.Context(), data, 0, 3)
		if e != nil || !ok || string(b) != "abc" {
			t.Fatal(b, e)
		}
	}
}
