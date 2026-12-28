// A short capture can contain later logical file bytes even when some
// earlier extents lie beyond the available end of the member.
package truncated_test

import (
	"bytes"
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func Example() {
	ctx := context.Background()
	data := []byte("ABCDEFG")
	view, err := f.ReaderView("disk", "capture", bytes.NewReader(data), int64(len(data)), nil)
	if err != nil {
		panic(err)
	}
	v, err := f.NewVolume("sample", "v1", []f.Member{{ID: "disk", Role: "data", Size: 7, Version: "capture", View: view}})
	if err != nil {
		panic(err)
	}
	// Caller has checked a declared volume length of 12 bytes.
	expanded, err := v.Truncated(ctx, "metadata", "disk", 12)
	if err != nil {
		panic(err)
	}
	_, ok, err := f.Exact(ctx, expanded.Member().View, 6, 2)
	if err != nil {
		panic(err)
	}
	fmt.Println("complete pair", ok)
	runs, err := expanded.Translate(ctx, []f.Run{
		{Span: f.Span{Length: 5}, State: f.Data, Physical: 5, Member: "disk"},
		{Span: f.Span{Offset: 5, Length: 3}, State: f.Data, Physical: 1, Member: "disk"},
	})
	if err != nil {
		panic(err)
	}
	// Validate the result through the original authorized volume.
	obj, err := v.Map("file", 8, runs)
	if err != nil {
		panic(err)
	}
	err = obj.Read(ctx, f.Span{Length: 8}, func(p f.Piece) error {
		if p.State == f.Missing {
			fmt.Println(p.Offset, "missing", p.Length)
		} else {
			fmt.Println(p.Offset, string(p.Bytes))
		}
		return nil
	})
	if err != nil {
		panic(err)
	}
	// Output:
	// complete pair false
	// 0 FG
	// 2 missing 3
	// 5 BCD
}
