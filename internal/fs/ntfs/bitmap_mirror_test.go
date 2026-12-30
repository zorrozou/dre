package ntfs

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestBitmapWitnessOrderAndCoverage(t *testing.T) {
	var w recordWitness
	b := make([]byte, 512)
	b[1] = 8
	var a f.Piece
	a.Span = f.Span{Offset: 111, Length: 12}
	a.State = f.Data
	a.Bytes = b[:12]
	if err := w.observe(a, 111, b); err != nil {
		t.Fatal(err)
	}
	if _, err := w.reason(512); !errors.Is(err, f.ErrCorrupt) {
		t.Fatal(err)
	}
	if err := w.observe(a, 111, b); !errors.Is(err, f.ErrCorrupt) {
		t.Fatal(err)
	}
	a.Offset += 12
	for i := 0; i < 8; i++ {
		bad := a
		switch i {
		case 0:
			bad.Offset++
		case 1:
			bad.Length = 0
		case 2:
			bad.Length = 501
		case 3:
			bad.Bytes = bad.Bytes[:9]
		case 4:
			bad.State = f.Missing
		case 5:
			bad.State = f.Unreadable
		case 6:
			bad.State = ""
		case 7:
			bad.State = f.Zero
		}
		if e := w.observe(bad, 111, b); !errors.Is(e, f.ErrCorrupt) || w.seen != 12 || w.different || w.missing != 0 {
			t.Fatal(i, e, w)
		}
	}
	a.State = f.Missing
	a.Bytes = nil
	a.Length = 500
	if e := w.observe(a, 111, b); e != nil {
		t.Fatal(e)
	}
	if _, e := w.reason(512); e != nil || w.missing != 500 {
		t.Fatal(w, e)
	}
	if _, e := w.reason(513); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := (&disk{}).mirroredBitmap(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	// A declared mirror smaller than slot six cannot be extended.
	d := &disk{geometry: geometry{recordSize: 1024, cluster: 4096, mirror: 4096, limit: 1 << 20}, count: 48}
	if _, e := d.mirroredBitmap(t.Context()); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}

func FuzzBitmapWitness(t *testing.F) {
	for m := uint8(0); m < 10; m++ {
		t.Add(m, uint16(9), uint16(171))
	}
	t.Fuzz(func(t *testing.T, kind byte, pos, amount uint16) {
		var w recordWitness
		raw := make([]byte, 1024)
		// Nonzero reference bytes make a partial erasure distinguishable
		// from the complete blank case, even when the ends are fragmented.
		for i := range raw {
			raw[i] = byte(i%231) + 1
		}
		at := int(pos) % 1024
		mode := kind % 10
		n := int(amount)%512 + 1
		if at+n > len(raw) {
			n = len(raw) - at
		}
		first := append([]byte(nil), raw...)
		if mode == 0 || mode == 1 {
			clear(first)
		}
		if mode == 2 || mode == 9 {
			if at == 0 {
				first[1023] ^= 1
			} else {
				first[0] ^= 1
			}
		}
		if mode == 0 || mode == 3 || mode == 9 {
			n = 0
		}
		if mode == 4 {
			at = 0
			n = len(raw)
		}
		for part, pair := range [][2]int{{0, at}, {at, at + n}, {at + n, len(raw)}} {
			start, end := pair[0], pair[1]
			if start == end {
				continue
			}
			var piece f.Piece
			piece.Offset = 4096 + int64(start)
			piece.Length = int64(end - start)
			piece.Bytes = first[start:end]
			piece.State = f.Data
			if mode == 6 {
				piece.State = f.Decoded
			}
			if mode == 7 {
				piece.State = f.Rebuilt
			}
			if mode == 0 {
				piece.State = f.Zero
			}
			if part == 1 {
				piece.Bytes = nil
				piece.State = f.Missing
				if mode == 8 {
					piece.State = f.Unreadable
				}
			}
			if e := w.observe(piece, 4096, raw); e != nil {
				t.Fatal(e)
			}
		}
		_, err := w.reason(1024)
		accept := mode == 0 || mode >= 4 && mode <= 8
		if accept != (err == nil) || w.missing != int64(n) {
			t.Fatal(mode, at, n, w, err)
		}
	})
}
