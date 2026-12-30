package jbd2_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Two data transactions, two empty ones, then a revoke followed by a
// descriptor in the last transaction. Every block is checksum valid.
// Rotate the entire 128-slot log, independently of sequence wrap.
func retainedFixture(shift int, base uint32) []byte {
	img := make([]byte, 129*bs)
	pos := func(i int) int { return 1 + (i-1+shift)%128 }
	put := func(i int, page []byte) { copy(img[pos(i)*bs:], page) }
	hdr := block(4, 0)
	for i, n := range map[int]uint32{12: bs, 16: 129, 20: 1, 24: base + 6, 40: 19} {
		order.PutUint32(hdr[i:], n)
	}
	hdr[80] = 4
	copy(hdr[48:], uuid)
	copy(img, hdr)
	pin(img, uint32(pos(13)))
	for i, id := range map[int]uint32{1: base, 4: base + 1, 10: base + 4} {
		desc, data := block(1, id), bytes.Repeat([]byte{byte(i)}, bs)
		order.PutUint32(desc[12:], uint32(20+i))
		order.PutUint32(desc[16:], 10)
		order.PutUint32(desc[24:], crc(uuid, desc[8:12], data))
		resign(desc, bs-4)
		put(i, desc)
		put(i+1, data)
	}
	for n, i := range []int{3, 6, 7, 8, 12} {
		b := block(2, base+uint32(n))
		resign(b, 16)
		put(i, b)
	}
	revoke := block(5, base+4)
	order.PutUint32(revoke[12:], 24)
	order.PutUint64(revoke[16:], 21)
	resign(revoke, bs-4)
	put(9, revoke)
	return img
}

func retainedView(t testing.TB, b []byte, gaps ...int) f.View {
	t.Helper()
	var missing []f.Span
	for _, at := range gaps {
		missing = append(missing, f.Span{Offset: int64(at*bs + 27), Length: 1})
	}
	v, e := f.ReaderView("ring", "v1", bytes.NewReader(b), int64(len(b)), missing)
	if e != nil {
		t.Fatal(e)
	}
	return v
}

func TestRetainedBoundaries(t *testing.T) {
	for _, shift := range []int{0, 49, 119, 125, 127} {
		for _, base := range []uint32{2, 0xfffffffd} {
			ring := retainedFixture(shift, base)
			clean := scan(t, ring)
			if len(clean.Transactions) != 5 || clean.Rejected != 0 {
				t.Fatal(clean)
			}
			for slot := 1; slot <= 128; slot++ {
				want := 5
				switch {
				case slot <= 2:
					want = 4
				case slot <= 7:
					want = 1
				case slot <= 12:
					want = 0
				case slot >= 65:
					want = 4
				}
				at := 1 + (slot-1+shift)%128
				v := retainedView(t, ring, at)
				got, e := jbd2.ScanRetained(t.Context(), v, uuid, bs, 100)
				if want == 0 {
					if !errors.Is(e, f.ErrGap) || len(got.Transactions) > 0 {
						t.Fatal(shift, base, slot, got, e)
					}
				} else if e != nil || got.Rejected == 0 || got.Barrier == "" || got.Unreadable != 1 ||
					!reflect.DeepEqual(got.Transactions, clean.Transactions[:want]) {
					t.Fatal(shift, base, slot, want, got, e)
				}
				if idx, e := jbd2.Scan(t.Context(), v, uuid, bs, 100); !errors.Is(e, f.ErrGap) || len(idx.Transactions) != 0 {
					t.Fatal("strict", shift, base, slot, idx, e)
				}
			}
		}
	}
}

func TestRetainedRefusals(t *testing.T) {
	raw := retainedFixture(0, 2)
	for _, kind := range []string{"header", "unanchored", "wrong-head", "aged", "duplicate", "broken", "missing-revoke", "canceled", "identity"} {
		b := bytes.Clone(raw)
		ctx, cancel := context.WithCancel(t.Context())
		id := bytes.Clone(uuid)
		lost := []int{33}
		switch kind {
		case "header":
			lost = []int{0}
		case "unanchored":
			pin(b, 0)
		case "wrong-head":
			pin(b, 14)
		case "aged":
			order.PutUint32(b[24:], 9)
			pin(b, 13)
		case "duplicate":
			copy(b[34*bs:], b[12*bs:13*bs])
		case "broken":
			b[9*bs+70] ^= 1
		case "missing-revoke":
			lost = append(lost, 9)
		case "canceled":
			cancel()
		case "identity":
			id[3] ^= 1
		}
		got, e := jbd2.ScanRetained(ctx, retainedView(t, b, lost...), id, bs, 100)
		cancel()
		if e == nil || len(got.Transactions) != 0 {
			t.Fatal(kind, e, got)
		}
		if kind == "canceled" && !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
	for _, at := range []int{0, 1, 2} {
		b := bytes.Clone(raw)
		// A nonzero predecessor window cannot establish the oldest start.
		if at > 0 {
			b[(128-at)*bs+79] = 1
		}
		idx, e := jbd2.ScanRetained(t.Context(), retainedView(t, b, 31, 32, 33), uuid, bs, 100)
		want := 5
		if at != 0 {
			want--
		}
		if e != nil || len(idx.Transactions) != want || idx.Unreadable != 3 {
			t.Fatal(e, idx)
		}
	}
}

func FuzzRetainedGaps(fz *testing.F) {
	fz.Add(uint16(0), byte(0))
	fz.Add(uint16(0xffff), byte(1))
	fz.Add(uint16(9), byte(0xff))
	base := fixture()
	pin(base, 5)
	fz.Fuzz(func(t *testing.T, mask uint16, flip byte) {
		b := bytes.Clone(base)
		if flip != 0 {
			b[bs+int(flip)*17%(len(b)-bs)] ^= flip
		}
		var lost []int
		for i := 1; i < 8; i++ {
			if mask&(1<<i) != 0 {
				lost = append(lost, i)
			}
		}
		v := retainedView(t, b, lost...)
		idx, e := jbd2.ScanRetained(t.Context(), v, uuid, bs, 100)
		if e != nil {
			if len(idx.Transactions) > 0 {
				t.Fatal(e, idx)
			}
			return
		}
		if len(lost) == 0 {
			strict, e := jbd2.Scan(t.Context(), v, uuid, bs, 100)
			if e != nil || !reflect.DeepEqual(idx, strict) {
				t.Fatal(e, idx, strict)
			}
			return
		}
		if len(idx.Transactions) != 1 || idx.Transactions[0].Sequence != 0 ||
			idx.Unreadable != len(lost) || idx.Rejected == 0 ||
			mask&0x1c != 0 || len(idx.Transactions[0].Revoked) != 1 || idx.Transactions[0].Revoked[0] != 42 {
			t.Fatal(mask, flip, idx)
		}
	})
}
