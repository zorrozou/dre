package binary_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

func TestBinaryBudget(t *testing.T) {
	ds, err := driver.Select([]string{"wav", "webp", "sqlite", "bmp", "iso"})
	if err != nil || len(ds) != 5 {
		t.Fatal(err)
	}
	for _, d := range ds {
		source := make([]byte, 65536)
		copy(source[d.Offset:], d.Header)
		view, err := content.NewSource(bytes.NewReader(source), "id", c.ViewDescriptor{ID: "logical", Read: c.Span{Length: int64(len(source))}}, nil, 64, 1)
		if err != nil {
			t.Fatal(err)
		}
		q := c.Request{MaxRecord: 65536}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e := d.Check(ctx, view, 0, nil, q); !errors.Is(e, context.Canceled) {
			t.Fatal(d.Name, e)
		}
		if _, e := d.Check(t.Context(), view, 0, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(d.Name, e)
		}
	}
}

func FuzzBinaryBounds(f *testing.F) {
	ds, err := driver.Select([]string{"bmp", "webp", "wav", "sqlite", "iso"})
	if err != nil {
		f.Fatal(err)
	}
	for i := range ds {
		f.Add(byte(i), []byte("RIFF\x10\x00\x00\x00WAVEfmt \x04\x00\x00\x00\x00\x00\x00\x00"), uint32(65536))
	}
	f.Fuzz(func(t *testing.T, which byte, body []byte, limit uint32) {
		if len(body) > 8192 {
			return
		}
		d := ds[int(which)%len(ds)]
		data := make([]byte, 11+int(d.Offset)+max(128, len(body)))
		b := data[11+d.Offset:]
		copy(b, body)
		copy(b, d.Header)
		switch d.Name {
		case "webp":
			copy(b[8:], "WEBP")
		case "wav":
			copy(b[8:], "WAVE")
		case "bmp":
			le := func(j int, n byte) { copy(b[j:], []byte{n, 0, 0, 0}) }
			le(2, 100)
			le(6, 0)
			le(10, 54)
			le(14, 40)
		}
		q := c.Request{MaxRecord: 1 + int64(limit)}
		span := c.Span{Offset: 11, Length: int64(len(data) - 11)}
		v, e := content.NewSource(bytes.NewReader(data), "file", c.ViewDescriptor{ID: "scope", Read: span}, nil, 31, 0)
		if e != nil {
			t.Fatal(e)
		}
		x, e := d.Check(t.Context(), v, span.Offset, nil, q)
		if e != nil || len(x) > 1 {
			t.Fatal(e, len(x))
		}
		for _, m := range x {
			if m.End <= span.Offset+d.Offset || m.End > span.End() || m.End-span.Offset > q.MaxRecord || m.Anchor != d.Offset || m.Codec == "" || m.Result == "passed" || m.Reason == "" {
				t.Fatal(d.Name, m, span, q.MaxRecord)
			}
		}
	})
}
