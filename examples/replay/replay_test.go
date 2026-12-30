// Package replay shows a driver applying verified journal references.
// The test imports only the public driver package.
package replay_test

import (
	"bytes"
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func member(id, text string) f.Member {
	v, err := f.ReaderView(id, "original", bytes.NewReader([]byte(text)), int64(len(text)), nil)
	if err != nil {
		panic(err)
	}
	return f.Member{ID: id, Version: "original", Role: id, View: v, Size: int64(len(text))}
}

func Example() {
	ctx := context.Background()
	v, err := f.NewVolume("volume", "v1", []f.Member{member("data", "abcdefghij"), member("log", "--XYZ--")})
	if err != nil {
		panic(err)
	}
	// The driver has already determined commit order and excluded revoked writes.
	snapshot, err := v.Replay(ctx, "after-42", "data", []f.Run{
		{Span: f.Span{Offset: 2, Length: 3}, State: f.Data, Member: "log", Physical: 2, Reason: "checked transaction 42"},
		{Span: f.Span{Offset: 7, Length: 2}, State: f.Data, Member: "data", Physical: 2, Reason: "checkpoint copy"},
	})
	if err != nil {
		panic(err)
	}
	data, ok, err := f.Exact(ctx, snapshot.Member().View, 0, 10)
	if err != nil || !ok {
		panic("unreadable view")
	}
	fmt.Println(string(data))
	// A file occupies bytes [1,9). Its output must be reproducible without
	// the temporary snapshot. The second write still names the ORIGINAL data.
	out, err := snapshot.Translate(ctx, []f.Run{{Span: f.Span{Length: 8}, State: f.Data, Member: "data", Physical: 1}})
	if err != nil {
		panic(err)
	}
	for _, p := range out {
		fmt.Println(p.Offset, p.Length, p.Member, p.Physical)
	}
	file, err := v.Map("file", 8, out)
	if err != nil {
		panic(err)
	}
	b, ok, err := f.Exact(ctx, file, 0, 8)
	if err != nil || !ok {
		panic("unreadable output")
	}
	fmt.Println(string(b))
	// Output:
	// abXYZfgcdj
	// 0 1 data 1
	// 1 3 log 2
	// 4 2 data 5
	// 6 2 data 2
	// bXYZfgcd
}

// At point 41, a journal block covers [1,3). The next commit may
// already have overwritten [3,5) and there is no old copy of that part.
func Example_missing() {
	ctx := context.Background()
	v, err := f.NewVolume("volume", "v1", []f.Member{member("data", "abcdex"), member("log", "AB")})
	if err != nil {
		panic(err)
	}
	snap, err := v.ReplayWithGaps(ctx, "point-41", "data", []f.Run{
		{Span: f.Span{Offset: 1, Length: 2}, State: f.Data, Member: "log", Reason: "transaction 41"},
		{Span: f.Span{Offset: 3, Length: 2}, State: f.Missing, Reason: "later write without older copy"},
	})
	if err != nil {
		panic(err)
	}
	_, complete, err := f.Exact(ctx, snap.Member().View, 0, 6)
	if err != nil {
		panic(err)
	}
	fmt.Println("complete", complete)
	parts, err := snap.Translate(ctx, []f.Run{{Span: f.Span{Length: 5}, Physical: 1, State: f.Data, Member: "data"}})
	if err != nil {
		panic(err)
	}
	for _, p := range parts {
		fmt.Println(p.Offset, p.Length, p.State)
	}
	// Output:
	// complete false
	// 0 2 data
	// 2 2 missing
	// 4 1 data
}
