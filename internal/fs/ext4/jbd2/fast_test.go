package jbd2_test

import (
	"bytes"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestFastWindow(t *testing.T) {
	for _, n := range []uint32{2, 16, 256} {
		for start := 1; start <= 9; start++ {
			for _, id := range []uint32{0, 1, 0xffffffff} {
				b := append(activeRing(start, id, true), make([]byte, bs*n)...)
				order.PutUint32(b[16:], 10+n)
				order.PutUint32(b[40:], 51)
				order.PutUint32(b[84:], n%256)
				pin(b, 0)
				// The slot between the two regions belongs to neither reader.
				copy(b[10*bs:], block(1, id+1))
				v, _ := f.ReaderView("log", "1", bytes.NewReader(b), int64(len(b)), nil)
				a, w, e := jbd2.FastLog(t.Context(), v, uuid, bs, 100)
				if e != nil || a.Pending != 2 || w.First != 11 || w.End != 10+n || w.Sequence != id+1 {
					t.Fatal(start, id, n, a, w, e)
				}
				if _, e := replayLog(t, b, t.Context()); e == nil {
					t.Fatal("ordinary reader accepted fast journal")
				}
			}
		}
	}
	for _, bad := range []string{"disabled", "start", "head", "short", "zero", "large", "corrupt", "torn", "idle"} {
		b := append(activeRing(1, 7, bad != "torn"), make([]byte, bs*16)...)
		order.PutUint32(b[16:], 26)
		order.PutUint32(b[40:], 51)
		order.PutUint32(b[84:], 16)
		var head uint32
		switch bad {
		case "disabled":
			order.PutUint32(b[40:], 19)
		case "start":
			order.PutUint32(b[28:], 10)
		case "head":
			head = 10
		case "idle":
			order.PutUint32(b[28:], 0)
		case "short":
			order.PutUint32(b[84:], 1)
		case "zero":
			order.PutUint32(b[84:], 0)
		case "large":
			order.PutUint32(b[84:], ^uint32(0))
		}
		pin(b, head)
		if bad == "corrupt" {
			b[180] ^= 1
		}
		v, _ := f.ReaderView("log", "1", bytes.NewReader(b), int64(len(b)), nil)
		a, w, e := jbd2.FastLog(t.Context(), v, uuid, bs, 100)
		if e == nil || a.Pending != 0 || w.End != 0 {
			t.Fatal(bad, a, w, e)
		}
	}
}
