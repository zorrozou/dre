package units_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

// One aligned compressed cluster, two stored fragments, one logical slice.
// The prefix belongs to the evidence and is never guessed from a missing page.
func TestPaddedLZ4(t *testing.T) {
	data := []byte{0, 0, 0, 0, 0, 0, 0x13, 'a', 1, 0, 0x50, 1, 2, 3, 4, 5}
	want := []byte("aaaaaaaa\x01\x02\x03\x04\x05")
	for _, at := range []int64{-1, 2, 8, 15} {
		var members []f.Member
		u := &f.Unit{Codec: "lz4", PrefixAlign: 16, DecodedSize: 13, Skip: 5}
		for i, x := range [][]byte{data[:9], data[9:]} {
			id := []string{"one", "two"}[i]
			var gaps []f.Span
			if at >= 9*int64(i) && at < 9*int64(i)+int64(len(x)) {
				gaps = []f.Span{{Offset: at - 9*int64(i), Length: 1}}
			}
			src, e := f.ReaderView(id, "v", bytes.NewReader(x), int64(len(x)), gaps)
			if e != nil {
				t.Fatal(e)
			}
			members = append(members, f.Member{ID: id, Role: "data", Size: int64(len(x)), Version: "v", View: src})
			u.Inputs = append(u.Inputs, f.EncodedRange{Member: id, Length: int64(len(x))})
		}
		v, e := f.NewVolume("volume", "v", members)
		if e != nil {
			t.Fatal(e)
		}
		r := f.Run{Span: f.Span{Length: 7}, State: f.Decoded, Unit: u}
		obj := f.Object{Status: f.Live, Size: 7, Runs: []f.Run{r}}
		file, e := v.MapObject("id", obj)
		if e != nil {
			t.Fatal(e)
		}
		got, ok, e := f.Exact(t.Context(), file, 0, 7)
		if e != nil || ok != (at < 0) {
			t.Fatal(e, ok)
		}
		trace, e := layout.Trace(t.Context(), file, r.Span)
		if e != nil || len(trace.Evidence) != 1 {
			t.Fatal(e, trace)
		}
		if at >= 0 {
			if trace.Missing != 7 {
				t.Fatal(trace)
			}
			continue
		}
		p := trace.Evidence[0].Decoding
		if !bytes.Equal(got, want[5:12]) || p.PrefixPadding != 6 || p.Padding != 0 || p.EncodedSize != 16 || len(p.Inputs) != 2 || p.InputSHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || p.OutputSHA256 != fmt.Sprintf("%x", sha256.Sum256(want)) {
			t.Fatal(p, got)
		}
	}
}

func TestPrefixCacheBoundary(t *testing.T) {
	raw := []byte{0, 0, 0, 0, 0, 0, 0x13, 'a', 1, 0, 0x50, 1, 2, 3, 4, 5}
	src, e := f.ReaderView("disk", "v", bytes.NewReader(raw), 16, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("volume", "v", []f.Member{{ID: "disk", Role: "data", Size: 16, Version: "v", View: src}})
	if e != nil {
		t.Fatal(e)
	}
	r, e := f.NewPageReader(v, f.PageLimits{Units: 5, Expansion: 80, Retain: 1 << 16})
	if e != nil {
		t.Fatal(e)
	}
	u := f.Unit{Codec: "lz4", DecodedSize: 16, MinDecoded: 5, Inputs: []f.EncodedRange{{Member: "disk", Length: 16}}}
	for _, a := range []int64{16, 4, 0, 8, 16} {
		u.PrefixAlign = a
		p, e := r.Open(t.Context(), "one", u, false)
		if a <= 4 {
			if e != f.ErrCorrupt {
				t.Fatal(a, e)
			}
			continue
		}
		if e != nil || p.Descriptor().Read.Length != 13 {
			t.Fatal(p, e)
		}
	}
	stats := r.Stats()
	if stats.Hits != 1 || stats.Loads != 4 || stats.Reserved != 64 {
		t.Fatal(stats)
	}
}
