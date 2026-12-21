package fsdriver_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func tailFixture(t *testing.T, b []byte, gaps []f.Span) (f.Volume, f.Object) {
	t.Helper()
	size := int64(len(b))
	view, e := f.ReaderView("disk", "v", bytes.NewReader(b), size, gaps)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("v", "commit", []f.Member{{ID: "p", Role: "data", Size: size, Version: "v", View: view}})
	if e != nil {
		t.Fatal(e)
	}
	o, e := f.FragmentObject(f.Key{Volume: "v", Object: "old"}, []f.Run{{Span: f.Span{Offset: 9, Length: size}, State: f.Data, Member: "p"}}, "size unavailable")
	if e != nil {
		t.Fatal(e)
	}
	return v, o
}

func TestEstimateTail(t *testing.T) {
	ctx := context.Background()
	b := make([]byte, 8192)
	b[4095] = 18
	v, o := tailFixture(t, b, nil)
	first := o.Runs[0]
	first.Length = 4096
	second := first
	second.Offset = 4096
	second.Physical = 4096
	o.Runs = []f.Run{first, second}
	check := func(v f.Volume, o f.Object, limit, size int64, result string) {
		t.Helper()
		a, e := v.EstimateTail(ctx, o, limit)
		if e != nil || a.Size != size || a.Fragment.Length != size || a.Fragment.Offset != 9 || a.Status != f.Historical || a.Evidence[len(a.Evidence)-1].Result != result {
			t.Fatal(a, e)
		}
		a.Runs[0].Member = "renamed"
		a.Fragment.Offset = 999
		a.Evidence[0].Reason = "other"
		if o.Size != 8192 || o.Fragment.Offset != 9 || o.Fragment.Length != 8192 || o.Runs[0].Member != "p" || o.Evidence[0].Reason != "size unavailable" {
			t.Fatal("mutated original")
		}
	}
	check(v, o, 4096, 8192, "unknown")
	check(v, o, 4097, 4096, "estimated")
	v2, o2 := tailFixture(t, b, []f.Span{{Offset: 6200, Length: 2}})
	check(v2, o2, 8192, 8192, "unknown")
	vz, oz := tailFixture(t, make([]byte, 8192), nil)
	check(vz, oz, 8192, 8192, "unknown")
	done, stop := context.WithCancel(ctx)
	stop()
	if _, e := v.EstimateTail(done, o, 4097); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := v.EstimateTail(ctx, o, 16<<20+1); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	o.Fragment = nil
	if _, e := v.EstimateTail(ctx, o, 2); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
}

func FuzzEstimateTail(fz *testing.F) {
	fz.Add([]byte{8, 14, 0, 0}, uint16(2))
	fz.Add([]byte{0}, uint16(12))
	fz.Fuzz(func(t *testing.T, b []byte, extra uint16) {
		if len(b) == 0 || len(b) > 16384 {
			return
		}
		v, o := tailFixture(t, b, nil)
		n := int(extra)%len(b) + 1
		out, e := v.EstimateTail(context.Background(), o, int64(n))
		if e != nil {
			t.Fatal(e)
		}
		expected := len(bytes.TrimRight(b, "\x00"))
		if expected <= len(b)-n {
			expected = len(b)
		}
		if out.Size != int64(expected) || out.Fragment.Length != out.Size || o.Size != int64(len(b)) || out.Status != f.Historical {
			t.Fatal(len(b), n, expected, out.Size)
		}
	})
}
