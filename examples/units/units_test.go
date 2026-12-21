package units_test

import (
	"bytes"
	"compress/zlib"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

// An externally compiled reader reconstructs a slice of a compressed unit
// crossing two independent members, without exposing either source path.
func TestTwoMembersOneSlice(t *testing.T) {
	ctx := t.Context()
	original := bytes.Repeat([]byte("section of a shared file"), 1400)
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	if _, e := w.Write(original); e != nil {
		t.Fatal(e)
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	stored := b.Bytes()
	split := len(stored) / 2
	members := []f.Member{
		{ID: "left", Role: "data", Size: int64(split + 2), Version: "1"},
		{ID: "right", Role: "extra", Size: int64(len(stored) - split + 7), Version: "1"},
	}
	for i, data := range [][]byte{append([]byte("00"), stored[:split]...), append([]byte("another"), stored[split:]...)} {
		m := &members[i]
		v, e := f.ReaderView(m.ID, m.Version, bytes.NewReader(data), m.Size, nil)
		if e != nil {
			t.Fatal(e)
		}
		m.View = v
	}
	inputs := []f.EncodedRange{{Member: "left", Physical: 2, Length: int64(split)}, {Member: "right", Physical: 7, Length: int64(len(stored) - split)}}
	unit := &f.Unit{Codec: "zlib", DecodedSize: int64(len(original)), Skip: 17, Inputs: inputs}
	file := f.Object{Status: f.Live, Size: 2100, Runs: []f.Run{{Span: f.Span{Length: 2100}, State: f.Decoded, Unit: unit}}}
	for _, missing := range []bool{false, true} {
		if missing {
			members[1].View = nil
		}
		v, e := f.NewVolume("volume", "epoch", members)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = v.MapObjectLimit("piece", file, 2100); !errors.Is(e, f.ErrBudget) {
			t.Fatal("small slice bypassed full charge", e)
		}
		view, e := v.MapObject("piece", file)
		if e != nil {
			t.Fatal(e)
		}
		data, ok, e := f.Exact(ctx, view, 1500, 99)
		if e != nil || ok == missing || !missing && !bytes.Equal(data, original[1517:1616]) {
			t.Fatal(e, ok)
		}
		trace, e := layout.Trace(ctx, view, f.Span{Offset: 1500, Length: 99})
		if e != nil || len(trace.Evidence) != 1 {
			t.Fatal(trace, e)
		}
		proof := trace.Evidence[0].Decoding
		if proof == nil || proof.OutputOffset != 1517 || len(proof.Inputs) != 2 || proof.Inputs[0].Physical != 2 || proof.Inputs[0].SourceID != "left" {
			t.Fatal(proof)
		}
		if missing {
			if trace.Missing != 99 || proof.OutputSHA256 != "" || proof.Inputs[1].State != f.Missing {
				t.Fatal(trace)
			}
		} else if trace.Decoded != 99 || trace.Direct != 0 || proof.Inputs[1].Physical != 7 || proof.Inputs[1].SourceID != "right" || len(proof.OutputSHA256) != 64 {
			t.Fatal(trace)
		}
	}
}
