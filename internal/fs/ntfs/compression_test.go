package ntfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func compressionFixture(t *testing.T, pairs []byte, count, stored int64) (*disk, attribute) {
	t.Helper()
	b := make([]byte, 72+len(pairs))
	copy(b[72:], pairs)
	le.PutUint16(b[32:], 72)
	le.PutUint16(b[34:], 4)
	le.PutUint64(b[24:], uint64(count-1))
	le.PutUint64(b[40:], uint64(count)*4096)
	le.PutUint64(b[64:], uint64(stored)*4096)
	a := attribute{bytes: b, kind: dataAttr, flags: 1, nonresident: true, size: count * 4096, initialized: count * 4096}
	bits := make([]byte, 16)
	view, err := f.ReaderView("bitmap", "v", bytes.NewReader(bits), 16, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &disk{geometry: geometry{cluster: 4096, limit: 128 * 4096}, m: f.Member{ID: "data"}, allocated: bitmap{view: view}}, a
}

func TestCompressionUnitShape(t *testing.T) {
	ctx := t.Context()
	// Hole, then data within the same frame is neither raw nor valid
	// LZNT1. An adjacent well-formed compressed frame is independent.
	d, a := compressionFixture(t, []byte{1, 12, 0x11, 5, 3, 1, 15, 0}, 32, 5)
	runs, err := d.fileRuns(ctx, record{}, a)
	if err != nil || len(runs) != 2 || runs[0].State != f.Missing || runs[0].Length != 65536 || runs[1].State != f.Decoded || runs[1].Unit.Inputs[0].Physical != 7*4096 {
		t.Fatal(runs, err)
	}
	// A tiny initialized portion of a deleted file does not authorize
	// any bytes in the uninitialized region, even in the same frame.
	a.initialized = 65537
	runs, err = d.fileRuns(ctx, record{}, a)
	if err != nil || len(runs) != 3 || runs[1].Length != 1 || runs[1].Unit.MinDecoded != 1 || runs[2].State != f.Zero || runs[2].Length != 65535 {
		t.Fatal(runs, err)
	}
	cancel, stop := context.WithCancel(ctx)
	stop()
	if _, e := d.fileRuns(cancel, record{}, a); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	// About 4 TiB of logical zeros must not expand into millions of runs.
	d, a = compressionFixture(t, []byte{4, 0, 0, 0, 64, 0}, 1<<30, 0)
	runs, err = d.fileRuns(ctx, record{}, a)
	if err != nil || len(runs) != 1 || runs[0].Length != 1<<42 || runs[0].State != f.Zero {
		t.Fatal(runs, err)
	}
}
func FuzzNTFSCompression(t *testing.F) {
	t.Add([]byte{0x11, 1, 1, 1, 15, 0x11, 1, 2, 1, 15, 0}, uint16(1))
	t.Add([]byte{0x11, 2, 3, 1, 30, 0}, uint16(65535))
	t.Fuzz(func(t *testing.T, raw []byte, delta uint16) {
		if len(raw) > 4096 {
			return
		}
		d, a := compressionFixture(t, raw, 32, 2)
		a.initialized -= int64(delta)
		runs, err := d.fileRuns(t.Context(), record{}, a)
		if err != nil {
			return
		}
		var pos int64
		for _, r := range runs {
			if r.Offset != pos || !r.Span.Valid() || r.End() > a.size {
				t.Fatalf("bad run: %+v", r)
			}
			if (r.State == f.Decoded) != (r.Unit != nil) {
				t.Fatal(r)
			}
			if r.End() > a.initialized && r.State != f.Zero {
				t.Fatal(r)
			}
			pos = r.End()
		}
		if pos != a.size {
			t.Fatal(pos)
		}
	})
}
