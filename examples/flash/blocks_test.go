package flash_test

import (
	"bytes"
	"slices"
	"testing"

	m "github.com/zorrozou/dre/pkg/flash"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

func TestSeparatedBlocks(t *testing.T) {
	v, e := f.ReaderView("media", "stable", bytes.NewReader([]byte("@xy!@abc@xyz")), 12, nil)
	if e != nil {
		t.Fatal(e)
	}
	ref := func(at, physical, order int, state m.State) m.BlockRef {
		return m.BlockRef{Candidate: m.Candidate{Key: m.Key{Image: "i", Volume: "v", Logical: uint64(at)}, Order: uint64(order), Physical: int64(physical), State: state, Source: "checked"}, Record: int64(physical * 4), Address: int64(physical*4 + 1)}
	}
	refs := []m.BlockRef{ref(2, 0, 4, m.Present), ref(0, 2, 8, m.FailedMove), ref(0, 1, 6, m.Present)}
	cfg := m.BlockLayout{Image: "i", Volume: "v", Kind: "toy", Unit: 3, Length: 8}
	open := func() *m.Blocks {
		b, e := m.NewBlocks(t.Context(), "file", v, cfg, refs)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	b := open()
	slices.Reverse(refs)
	if open().Descriptor().Version != b.Descriptor().Version {
		t.Fatal("order-dependent identity")
	}
	clear(refs)
	var data []byte
	e = b.Read(t.Context(), f.Span{Offset: 1, Length: 7}, func(p f.Piece) error { data = append(data, p.Bytes...); return nil })
	if e != nil || string(data) != "bcxy" {
		t.Fatal(data, e)
	}
	proof, e := layout.Trace(t.Context(), b, b.Descriptor().Read)
	if e != nil || proof.Direct != 5 || proof.Missing != 3 || proof.Evidence[0].Mapping.Kind != "flash-toy-reverted" {
		t.Fatal(proof, e)
	}
	c, e := b.Decision(0)
	if e != nil || !c.Reverted {
		t.Fatal(c, e)
	}
	clear(c.Observed)
	c, e = b.Decision(0)
	if e != nil || c.Observed[0].State != m.FailedMove {
		t.Fatal(c, e)
	}
}
