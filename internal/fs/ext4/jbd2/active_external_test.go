package jbd2_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Start in the final slot. A single descriptor wraps to the first
// usable page. The next transaction revokes its target across sequence 0.
func activeDevice() ([]byte, []byte) {
	owner := []byte("origin-123456789")
	b := append(bytes.Clone(fixture()[:2*bs]), fixture()...)
	h := b[2*bs : 3*bs]
	for i, n := range map[int]uint32{16: 10, 20: 3, 24: math.MaxUint32, 28: 9, 64: 1} {
		order.PutUint32(h[i:], n)
	}
	copy(h[256:], owner)
	pin(h, 9)
	return b, owner
}

func TestActiveDevice(t *testing.T) {
	for _, mode := range []string{"valid", "headless", "no-owner", "same-owner", "other-owner", "all-zero", "two-users", "header", "start", "idle", "head", "length", "payload", "revoke", "fast", "torn", "foreign", "gap", "cancel", "short", "target"} {
		b, owner := activeDevice()
		h := b[2*bs : 3*bs]
		id := bytes.Clone(uuid)
		blocks := uint64(100)
		var gaps []f.Span
		ctx, cancel := context.WithCancel(t.Context())
		switch mode {
		case "headless":
			order.PutUint32(h[88:], 0)
		case "no-owner":
			owner = nil
		case "same-owner":
			owner = id
		case "other-owner":
			owner[0] ^= 1
		case "all-zero":
			clear(owner)
			clear(h[256:272])
		case "two-users":
			order.PutUint32(h[64:], 2)
		case "header":
			order.PutUint32(h[20:], 2)
		case "start":
			order.PutUint32(h[28:], 2)
		case "idle":
			order.PutUint32(h[28:], 0)
			order.PutUint32(h[24:], 2)
			order.PutUint32(h[88:], 7)
		case "head":
			order.PutUint32(h[88:], 1)
		case "length":
			order.PutUint32(h[16:], 9)
		case "payload":
			b[3*bs+17] ^= 1
		case "revoke":
			b[5*bs+61] ^= 1
		case "fast":
			order.PutUint32(h[40:], 19|32)
		case "torn":
			b[6*bs+16] ^= 1
		case "foreign":
			id[2] ^= 1
		case "gap":
			gaps = []f.Span{{Offset: 8*bs + 34, Length: 1}}
		case "cancel":
			cancel()
		case "short":
			b = b[:len(b)-1]
		case "target":
			blocks = 42
		}
		pin(h, order.Uint32(h[88:]))
		v, e := f.ReaderView("device", "v1", bytes.NewReader(b), int64(len(b)), gaps)
		if e != nil {
			t.Fatal(e)
		}
		a, e := jbd2.ActiveExternal(ctx, v, id, owner, bs, blocks)
		cancel()
		if mode != "valid" && mode != "headless" {
			if e == nil || a.Pending != 0 || len(a.Index.Transactions) != 0 {
				t.Fatal(mode, a, e)
			}
			if mode == "cancel" && !errors.Is(e, context.Canceled) || mode == "gap" && !errors.Is(e, f.ErrGap) {
				t.Fatal(mode, e)
			}
			continue
		}
		if e != nil || a.Start != 9 || a.FirstBlock != 3 || a.Pending != 2 || len(a.Index.Transactions) != 2 || a.Index.Head != 7 || a.Epoch || a.Incomplete {
			t.Fatal(mode, a, e)
		}
		c, after, e := a.Through(math.MaxUint32)
		if e != nil || c.Index.Head != 5 || c.FirstBlock != 3 || len(after) != 1 || after[0].Sequence != 0 || len(after[0].Revoked) != 1 || after[0].Revoked[0] != 42 {
			t.Fatal(mode, c, after, e)
		}
		tx := c.Index.Transactions[0]
		if tx.Start != 9 || tx.Commit != 4 || len(tx.Blocks) != 1 || tx.Blocks[0].LogBlock != 3 || tx.Blocks[0].Target != 42 {
			t.Fatal(tx)
		}
		if _, e = jbd2.ScanExternal(t.Context(), v, id, owner, bs, blocks); e == nil {
			t.Fatal("pending journal accepted as clean")
		}
	}
}

func FuzzActiveDevice(fz *testing.F) {
	fz.Add(uint16(2*bs+25), []byte{1}, true)
	fz.Add(uint16(3*bs+212), []byte{7}, false)
	fz.Add(uint16(0), []byte{}, true)
	fz.Fuzz(func(t *testing.T, at uint16, change []byte, seal bool) {
		b, owner := activeDevice()
		copy(b[int(at)%len(b):], change)
		h := b[2*bs : 3*bs]
		if seal {
			pin(h, order.Uint32(h[88:]))
		}
		v, e := f.ReaderView("device", "v1", bytes.NewReader(b), int64(len(b)), nil)
		if e != nil {
			t.Fatal(e)
		}
		a, e := jbd2.ActiveExternal(t.Context(), v, uuid, owner, bs, 100)
		if e != nil {
			if a.Pending != 0 || len(a.Index.Transactions) > 0 {
				t.Fatal(a)
			}
			return
		}
		if a.FirstBlock != 3 || a.Start < 3 || a.Start >= 10 || a.Incomplete || a.Epoch || a.Pending <= 0 || len(a.Index.Transactions) != a.Pending || !bytes.Equal(h[256:272], owner) || order.Uint32(h[64:]) != 1 {
			t.Fatal(a)
		}
		next := a.Start
		for i := 0; i < a.Pending; i++ {
			tx := a.Index.Transactions[a.Pending-1-i]
			if tx.Start != next || tx.Sequence != a.FirstSequence+uint32(i) || tx.Commit < 3 || tx.Commit >= 10 {
				t.Fatal(tx)
			}
			for _, ref := range tx.Blocks {
				if ref.LogBlock < 3 || ref.LogBlock >= 10 || ref.Target >= 100 {
					t.Fatal(ref)
				}
			}
			next = 3 + (tx.Commit-2)%7
		}
		if next != a.Index.Head {
			t.Fatal(a)
		}
	})
}
