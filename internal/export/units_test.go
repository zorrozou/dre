package export

import (
	"bytes"
	"compress/zlib"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestUnitIntegrityBeforePublish(t *testing.T) {
	ctx := t.Context()
	var packed bytes.Buffer
	w := zlib.NewWriter(&packed)
	if _, e := w.Write([]byte("good output")); e != nil {
		t.Fatal(e)
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	size := int64(packed.Len())
	src, err := f.ReaderView("disk", "1", bytes.NewReader(packed.Bytes()), size, nil)
	if err != nil {
		t.Fatal(err)
	}
	vol, err := f.NewVolume("volume", "v", []f.Member{{ID: "data", Role: "data", Version: "1", Size: size, View: src}})
	if err != nil {
		t.Fatal(err)
	}
	span := c.Span{Length: 11}
	u := c.Unit{Codec: "zlib", Inputs: []c.EncodedRange{{Member: "data", Length: size}}, DecodedSize: 11}
	file := c.Object{Status: f.Live, Size: 11, Runs: []c.Run{{Span: span, State: c.Decoded, Unit: &u}}}
	v, err := vol.MapObject("test", file)
	if err != nil {
		t.Fatal(err)
	}
	var x = c.Candidate{File: &file}
	if err = v.Read(ctx, span, func(p content.Piece) error { x.Content = []c.Extent{p.Extent}; return nil }); err != nil {
		t.Fatal(err)
	}
	proof, err := checkUnits(v, x)
	if err != nil {
		t.Fatal(err)
	}
	if data, ok, e := f.Exact(ctx, proof, 0, 11); e != nil || !ok || string(data) != "good output" {
		t.Fatal(e)
	}
	x.Content[0].Decoding.Inputs[0].Physical++
	if _, _, e := f.Exact(ctx, proof, 0, 11); !errors.Is(e, c.ErrIdentity) {
		t.Fatal("altered stored location allowed", e)
	}
	x.Content[0].Decoding.Inputs[0].Physical--
	x.Content[0].Decoding.OutputSHA256 = x.Content[0].Decoding.InputSHA256
	if _, _, e := f.Exact(ctx, proof, 0, 11); !errors.Is(e, c.ErrIdentity) {
		t.Fatal("wrong output digest allowed", e)
	}
	x.Content = nil
	if _, e := checkUnits(v, x); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("proof required")
	}
}
