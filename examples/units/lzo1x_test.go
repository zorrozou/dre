package units_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

// An independent compressed block crosses the member boundary. The last
// three bytes are still necessary for a read near the start of the file.
func TestLZO1X(t *testing.T) {
	raw := []byte{20, 'a', 'b', 'c', 232, 0, 17, 0, 0}
	want := []byte("abcabcabcab")
	for cut := 1; cut < len(raw); cut++ {
		for fault := -2; fault < len(raw); fault++ {
			data := bytes.Clone(raw)
			if fault == -2 {
				data[len(data)-1] = 1
			}
			u := f.Unit{Codec: "lzo1x", DecodedSize: 11}
			var members []f.Member
			for i, id := range []string{"left", "right"} {
				a, b := []int{0, cut, len(raw)}[i], []int{cut, len(raw)}[i]
				var missing []f.Span
				if fault >= a && fault < b {
					missing = []f.Span{{Offset: int64(fault - a), Length: 1}}
				}
				n := int64(b - a)
				view, e := f.ReaderView(id, "v", bytes.NewReader(data[a:b]), n, missing)
				if e != nil {
					t.Fatal(e)
				}
				members = append(members, f.Member{ID: id, Role: "data", Version: "v", Size: n, View: view})
				u.Inputs = append(u.Inputs, f.EncodedRange{Member: id, Length: n})
			}
			v, e := f.NewVolume("vol", "v", members)
			if e != nil {
				t.Fatal(e)
			}
			p, e := f.NewPageReader(v, f.PageLimits{Units: 2, Expansion: 22, Retain: 1 << 16})
			if e != nil {
				t.Fatal(e)
			}
			for attempts := 0; attempts < 2; attempts++ {
				page, e := p.Open(t.Context(), "root", u, false)
				if fault >= 0 {
					if e != f.ErrGap {
						t.Fatal(cut, fault, e)
					}
					continue
				}
				if fault == -2 {
					if e != f.ErrCorrupt {
						t.Fatal(cut, fault, e)
					}
					continue
				}
				if e != nil {
					t.Fatal(e)
				}
				got, ok, e := f.Exact(t.Context(), page, 0, 11)
				if e != nil || !ok || !bytes.Equal(got, want) {
					t.Fatal(got, ok, e)
				}
			}
			stats := p.Stats()
			if fault == -1 {
				if stats.Hits != 1 || stats.Reserved != 11 {
					t.Fatal(stats)
				}
			} else if stats.Hits != 0 || stats.Reserved != 22 || stats.Entries != 0 {
				t.Fatal(stats)
			}
			u.Skip = 2
			w := f.Span{Length: 5}
			obj := f.Object{Status: f.Live, Size: 5, Runs: []f.Run{{Span: w, State: f.Decoded, Unit: &u}}}
			file, e := v.MapObject("obj", obj)
			if e != nil {
				t.Fatal(e)
			}
			trace, e := layout.Trace(t.Context(), file, w)
			if e != nil || len(trace.Evidence) != 1 {
				t.Fatal(e, trace)
			}
			if fault != -1 {
				if trace.Missing != 5 || trace.Decoded != 0 {
					t.Fatal(trace)
				}
				continue
			}
			got, ok, e := f.Exact(t.Context(), file, 0, 5)
			d := trace.Evidence[0].Decoding
			if e != nil || !ok || !bytes.Equal(got, want[2:7]) || d == nil || d.Codec != "lzo1x" || d.OutputOffset != 2 || len(d.Inputs) != 2 || d.InputSHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) || d.OutputSHA256 != fmt.Sprintf("%x", sha256.Sum256(want)) {
				t.Fatal(trace, got, e)
			}
		}
	}
}

// The driver knows where each independent stream starts and stops.
// Keep the complete second stream, then select a decoded interval.
func TestFrameAcrossMembers(t *testing.T) {
	blocks := [][]byte{{9, 0, 0, 0, 20, 'a'}, {'b', 'c', 232, 0, 17, 0, 0, 7, 0, 0, 0, 18, 'z'}, {0, 0, 17, 0, 0, 0, 0}}
	var member []f.Member
	var inputs []f.EncodedRange
	for i, raw := range blocks {
		id := []string{"a", "b", "c"}[i]
		size := int64(len(raw))
		src, err := f.ReaderView(id, "1", bytes.NewReader(raw), size, nil)
		if err != nil {
			t.Fatal(err)
		}
		member = append(member, f.Member{ID: id, Role: "data", Size: size, Version: "1", View: src})
		inputs = append(inputs, f.EncodedRange{Member: id, Length: size})
	}
	v, e := f.NewVolume("vol", "1", member)
	if e != nil {
		t.Fatal(e)
	}
	// Lengths are known in this fixture. In a driver first verify the
	// frame's own boundaries, checksums and stored order.
	second, e := f.SliceEncoded(inputs, f.Span{Offset: 17, Length: 7})
	if e != nil || len(second) != 2 || second[0].Member != "b" || second[0].Physical != 11 || second[0].Length != 2 || second[1].Member != "c" || second[1].Length != 5 {
		t.Fatal(second, e)
	}
	stream := f.Run{Span: f.Span{Length: 3}, State: f.Decoded, Unit: &f.Unit{Codec: "lzo1x", DecodedSize: 3, Inputs: second}}
	part, e := f.SliceRun(stream, f.Span{Offset: 1, Length: 2})
	if e != nil {
		t.Fatal(e)
	}
	part.Offset = 0
	view, e := v.MapObject("two", f.Object{Status: f.Live, Size: 2, Runs: []f.Run{part}})
	if e != nil {
		t.Fatal(e)
	}
	got, ok, e := f.Exact(t.Context(), view, 0, 2)
	if e != nil || !ok || string(got) != "zz" {
		t.Fatal(got, ok, e)
	}
}
