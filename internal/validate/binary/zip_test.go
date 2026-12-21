package binary_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func stdZIP(n int) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := 0; i < n; i++ {
		w, e := z.CreateHeader(&zip.FileHeader{Name: string(rune('a' + i)), Method: uint16(8 * (i % 2))})
		if e != nil {
			panic(e)
		}
		if _, e = w.Write(bytes.Repeat([]byte("unit"), i+1)); e != nil {
			panic(e)
		}
	}
	if e := z.Close(); e != nil {
		panic(e)
	}
	return b.Bytes()
}
func zipSource(data []byte, start, limit int64) content.View {
	v, e := content.NewSource(bytes.NewReader(data), "disk", c.ViewDescriptor{ID: "disk", Read: c.Span{Offset: start, Length: int64(len(data)) - start}}, nil, 17, limit)
	if e != nil {
		panic(e)
	}
	return v
}
func TestZIPBoundary(t *testing.T) {
	b := stdZIP(5)
	data := bytes.Repeat(b, 2)
	sz := int64(len(b))
	q := c.Request{MaxRecord: sz, MaxExpanded: 60}
	at := 2*sz - 22
	for _, start := range []int64{0, sz, sz + 1} {
		got, e := bin.ZIP(t.Context(), zipSource(data, start, 0), at, nil, q)
		if e != nil || len(got) != 1 {
			t.Fatal(start, got, e)
		}
		m := got[0]
		if start > sz {
			if m.Result != "unbounded" || m.Back != 0 {
				t.Fatal("outside view", m)
			}
		} else if m.Result != "passed" || m.Anchor != sz-22 || at-m.Back != sz || m.End != 2*sz {
			t.Fatal(m)
		}
	}
	q.MaxExpanded--
	x, e := bin.ZIP(t.Context(), zipSource(data, 0, 0), at, nil, q)
	if e != nil || len(x) != 1 || x[0].Result != "structured" {
		t.Fatal(x, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := bin.ZIP(ctx, zipSource(data, 0, 0), at, nil, q); e != context.Canceled {
		t.Fatal(e)
	}
	for _, n := range []int64{1, 21, 22, 27, 63, 137, 211, 352, 427, 530} {
		if _, e := bin.ZIP(t.Context(), zipSource(data, 0, n), at, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(n, e)
		}
	}
	for i := int64(1); i < sz; i++ {
		q.MaxRecord = i
		x, e := bin.ZIP(t.Context(), zipSource(data, 0, 0), at, nil, q)
		if e != nil || len(x) > 1 || len(x) == 1 && (x[0].Back != 0 || x[0].Result != "unbounded") {
			t.Fatal(i, e, x)
		}
	}
}
func FuzzZIP(f *testing.F) {
	for _, n := range []int{0, 1, 2, 7} {
		f.Add(stdZIP(n))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 22 || len(b) > 1<<18 {
			return
		}
		at := int64(bytes.LastIndex(b, []byte(bin.ZIPEnd)))
		if at < 0 {
			at = int64(len(b)) - 22
		}
		ctx := t.Context()
		x, e := bin.ZIP(ctx, zipSource(b, 0, 1<<20), at, nil, c.Request{MaxRecord: 1 << 18, MaxExpanded: 1 << 16})
		if e != nil && !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		for _, z := range x {
			if z.End <= at || z.End > int64(len(b)) || z.Back < 0 || z.Back > at || z.Anchor != z.Back {
				t.Fatal(z)
			}
		}
	})
}
