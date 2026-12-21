// A contributor only needs the public driver package to return a list
// from Open after validating a bounded directory and its physical claims.
package objectlist_test

import (
	"context"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func openList() f.Scanner {
	unit := &f.Unit{Codec: "zlib", DecodedSize: 200, Inputs: []f.EncodedRange{{Member: "data", Physical: 512, Length: 40}}}
	links := []f.Link{{Path: "report", Visibility: f.Visible, Proven: true, Reason: "verified directory"}}
	return f.ObjectList{
		Issues: []f.Finding{{Check: "tree", Result: "partial", Reason: "sibling subtree unavailable"}},
		Objects: []f.Object{
			{Key: f.Key{Volume: "readonly", Object: "17"}, Links: links, Status: f.Live, Size: 200, Runs: []f.Run{{Span: f.Span{Length: 200}, State: f.Decoded, Unit: unit}}},
			{Key: f.Key{Volume: "readonly", Object: "18"}, Links: []f.Link{{Path: "empty", Visibility: f.Visible, Proven: true, Reason: "verified directory"}}, Status: f.Live},
		},
	}
}

func TestOpenAndResume(t *testing.T) {
	ctx := context.Background()
	s := openList()
	first, e := s.Next(ctx, 0, 1)
	if e != nil || first.Done || first.Next != 1 || len(first.Objects) != 1 || len(first.Issues) != 1 {
		t.Fatal(first, e)
	}
	first.Objects[0].Runs[0].Unit.Inputs[0].Physical = 999
	first.Objects[0].Links[0].Path = "edited"
	first.Issues[0].Reason = "edited"
	again, e := s.Next(ctx, 0, 2)
	if e != nil || !again.Done || again.Next != 2 || again.Objects[0].Runs[0].Unit.Inputs[0].Physical != 512 || again.Objects[0].Links[0].Path != "report" || again.Issues[0].Reason == "edited" {
		t.Fatal(again, e)
	}
	// Reconstruct the exact same order after a process restart.
	last, e := openList().Next(ctx, first.Next, 128)
	if e != nil || !last.Done || last.Next != 2 || len(last.Issues) != 0 || len(last.Objects) != 1 || last.Objects[0].Key.Object != "18" {
		t.Fatal(last, e)
	}
}
