package layout_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

func mbr(b []byte, n int, kind byte, first, length uint32) {
	b[510] = 0x55
	b[511] = 0xaa
	r := b[446+n*16:]
	r[4] = kind
	binary.LittleEndian.PutUint32(r[8:], first)
	binary.LittleEndian.PutUint32(r[12:], length)
}
func view(t *testing.T, b []byte, gaps ...f.Span) f.View {
	t.Helper()
	v, e := f.ReaderView("unit", "1", bytes.NewReader(b), int64(len(b)), gaps)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestPartitionClipsToGrant(t *testing.T) {
	b := make([]byte, 12*4096+15)
	mbr(b, 0, 0x83, 8, 8)
	copy(b[8*4096:], "expected")
	ctx := context.Background()
	v, info, e := layout.OpenPartition(ctx, view(t, b, f.Span{Offset: 8*4096 + 12, Length: 1}), 4096, 1)
	if e != nil || info.Status != "degraded" || info.Selected.Declared.Length != 8*4096 || v.Descriptor().Read != (f.Span{Length: 4*4096 + 15}) {
		t.Fatal(e, info)
	}
	x, yes, e := f.Exact(ctx, v, 0, 8)
	if e != nil || !yes || string(x) != "expected" {
		t.Fatal(x, e)
	}
	for _, off := range []int64{-1, 12, 4*4096 + 15} {
		if _, ok, _ := f.Exact(ctx, v, off, 1); ok {
			t.Fatal("unavailable read", off)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = layout.Inspect(ctx, view(t, b), 0); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestRefuseOverlapAndBadNumber(t *testing.T) {
	b := make([]byte, 32<<10)
	mbr(b, 0, 0x83, 8, 8)
	mbr(b, 1, 0x83, 10, 9)
	v := view(t, b)
	for _, n := range []int{-1, 0, 1, 2, 16385} {
		if p, _, e := layout.OpenPartition(context.Background(), v, 512, n); p != nil || e == nil {
			t.Fatal(n)
		}
	}
}
func FuzzPartitions(t *testing.F) {
	b := make([]byte, 4<<10)
	mbr(b, 0, 0x83, 2, 4)
	t.Add(b)
	t.Add([]byte("EFI PART"))
	t.Fuzz(func(t *testing.T, p []byte) {
		if len(p) == 0 || len(p) > 128<<10 {
			return
		}
		v, info, e := layout.OpenPartition(context.Background(), view(t, p), 0, 1)
		if e != nil {
			return
		}
		if v == nil || info.Selected == nil || info.Status == "conflict" || info.Selected.Available.End() > int64(len(p)) || v.Descriptor().Read.Length > int64(len(p)) {
			t.Fatal(info)
		}
	})
}
