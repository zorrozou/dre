package jbd2_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func activeRing(start int, id uint32, committed bool) []byte {
	r := openRing(start, id)
	order.PutUint32(r[24:], id-1)
	order.PutUint32(r[28:], uint32(start))
	if committed {
		at := bs * (1 + (start+5)%9)
		c := r[at : at+bs]
		copy(c, block(2, id))
		resign(c, 16)
	}
	pin(r, 0)
	return r
}

func replayLog(t *testing.T, r []byte, ctx context.Context, gaps ...f.Span) (jbd2.Active, error) {
	t.Helper()
	v, e := f.ReaderView("ring", "v1", bytes.NewReader(r), int64(len(r)), gaps)
	if e != nil {
		t.Fatal(e)
	}
	return jbd2.ActiveLog(ctx, v, uuid, bs, 100)
}
func TestActive(t *testing.T) {
	for start := 1; start <= 9; start++ {
		for _, id := range []uint32{0, 1, 2, 0xffffffff} {
			for _, commit := range []bool{true, false} {
				r := activeRing(start, id, commit)
				x, e := replayLog(t, r, t.Context())
				want := 1
				if commit {
					want++
				}
				if e != nil || x.Pending != want || x.Incomplete == commit || len(x.Index.Transactions) != want || x.Index.Transactions[want-1].Sequence != id-1 || x.Start != uint32(start) {
					t.Fatal(start, id, x, e)
				}
				v, _ := f.ReaderView("ring", "v1", bytes.NewReader(r), int64(len(r)), nil)
				if _, e = jbd2.Scan(t.Context(), v, uuid, bs, 100); !errors.Is(e, jbd2.ErrUnsupported) {
					t.Fatal("active log accepted by historical reader")
				}
			}
		}
	}
	for _, label := range []string{"header", "payload", "descriptor", "first-commit", "tail", "gap", "head", "zero", "jump", "duplicate", "stale", "occupied", "cancel", "unsupported", "owner", "sequence", "no-first", "last-commit", "detached", "idle", "idle-head", "rollover"} {
		r := activeRing(1, 4, true)
		ctx, cancel := context.WithCancel(t.Context())
		var gaps []f.Span
		allow := false
		switch label {
		case "header":
			r[192] ^= 1
		case "payload":
			r[2*bs+101] ^= 1
		case "descriptor":
			r[4*bs+101] ^= 1
		case "first-commit":
			r[3*bs+16] ^= 1
		case "tail":
			r[6*bs+150] ^= 1
		case "gap":
			gaps = []f.Span{{Offset: 8*bs + 12, Length: 1}}
		case "head":
			pin(r, 4)
		case "zero":
			order.PutUint32(r[28:], 0)
			pin(r, 8)
		case "jump":
			order.PutUint32(r[28:], 4)
			pin(r, 4)
		case "duplicate":
			copy(r[8*bs:], r[7*bs:8*bs])
		case "stale":
			order.PutUint32(r[24:], 8)
			pin(r, 1)
		case "occupied":
			copy(r[7*bs:], bytes.Repeat([]byte{7}, bs))
		case "cancel":
			cancel()
		case "unsupported":
			order.PutUint32(r[40:], 19|32)
			pin(r, 1)
		case "owner":
			order.PutUint32(r[64:], 3)
			pin(r, 1)
		case "sequence":
			order.PutUint32(r[24:], 2)
			pin(r, 1)
		case "no-first":
			clear(r[bs : 4*bs])
		case "last-commit":
			r[7*bs+16] ^= 1
			allow = true
		case "detached":
			copy(r[9*bs:], block(2, 5))
			resign(r[9*bs:], 16)
		case "idle", "idle-head":
			order.PutUint32(r[28:], 0)
			order.PutUint32(r[24:], 5)
			pin(r, 8)
			if label == "idle-head" {
				pin(r, 9)
			} else {
				allow = true
			}
		case "rollover":
			r = activeRing(9, 0, true)
			pin(r, 9)
			allow = true
		}
		x, e := replayLog(t, r, ctx, gaps...)
		cancel()
		if (e == nil) != allow || e != nil && len(x.Index.Transactions) != 0 {
			t.Fatal(label, e, x)
		}
		if label == "last-commit" && (!x.Incomplete || x.Pending != 1) {
			t.Fatal(x)
		}
		if label == "idle" && (x.Pending != 0 || len(x.Index.Transactions) != 2) {
			t.Fatal(x)
		}
	}
}
func FuzzActiveLog(fz *testing.F) {
	fz.Add(byte(1), uint32(0), true, uint16(7960), []byte{1})
	fz.Add(byte(4), ^uint32(0), false, uint16(19), []byte{0})
	fz.Fuzz(func(t *testing.T, start byte, id uint32, commit bool, where uint16, patch []byte) {
		r := activeRing(1+int(start)%9, id, commit)
		i := int(where) % len(r)
		copy(r[i:], patch)
		if i < bs {
			pin(r, order.Uint32(r[88:]))
		}
		x, e := replayLog(t, r, t.Context())
		if e != nil {
			if x.Pending != 0 || len(x.Index.Transactions) != 0 {
				t.Fatal(x)
			}
			return
		}
		if x.Pending > len(x.Index.Transactions) || x.Pending < 0 || len(x.Index.Transactions) == 0 || x.Start != 0 && x.Pending == 0 || x.Start == 0 && x.Pending != 0 {
			t.Fatal(x)
		}
		next := x.Start
		for j := 0; j < x.Pending; j++ {
			tx := x.Index.Transactions[x.Pending-1-j]
			if tx.Sequence != x.FirstSequence+uint32(j) || tx.Start != next || tx.Commit < 1 || tx.Commit >= 10 {
				t.Fatal(x)
			}
			next = tx.Commit%9 + 1
		}
		if x.Pending != 0 && next != x.Index.Head {
			t.Fatal(x)
		}
	})
}
