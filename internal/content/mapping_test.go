package content

import (
	"bytes"
	"context"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestTranslationTrace(t *testing.T) {
	source, _ := NewSource(bytes.NewReader([]byte("abcdefgh")), "raw", c.ViewDescriptor{ID: "root", Read: c.Span{Length: 8}}, nil, 2, 0)
	var got []c.Extent
	step := c.Mapping{View: "prior", Kind: "cow", Logical: 120, Parent: "cow", Address: 1, Table: "exceptions", Record: 512}
	err := MappedRead(context.Background(), source, step, 6, func(p Piece) error {
		got = AppendExtent(got, p.Extent)
		return nil
	})
	if err != nil || len(got) != 1 || *got[0].Mapping != step || got[0].Length != 6 {
		t.Fatal(got, err)
	}
	ref := got[0]
	ref.Physical += 6
	ref.Offset += 6
	ref.Mapping = ShiftMapping(ref.Mapping, 6)
	ref.Mapping.Record += 16
	got = AppendExtent(got, ref)
	if len(got) != 2 || got[0].Mapping.Record != 512 || got[1].Mapping.Record != 528 {
		t.Fatal(got)
	}
	loop := step
	loop.Next = &loop
	if ValidMapping(&loop, 1) || sameMapping(&loop, &loop, 0) {
		t.Fatal("accepted unbounded trace")
	}
	if err = MappedRead(context.Background(), source, step, 6, func(Piece) error { return c.ErrBusy }); !errors.Is(err, c.ErrBusy) {
		t.Fatal(err)
	}
}
