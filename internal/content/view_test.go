package content_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"io"
	"math"
	"testing"
)

type short struct {
	seen int
	t    *testing.T
}

func (s *short) ReadAt(b []byte, o int64) (int, error) {
	s.seen++
	if o < 2 || o+int64(len(b)) > 10 || o < 7 && o+int64(len(b)) > 5 {
		s.t.Fatal("physical request outside grant")
	}
	b[0] = byte(o)
	return 1, io.ErrUnexpectedEOF
}
func TestGrantShortReads(t *testing.T) {
	r := &short{t: t}
	d := c.ViewDescriptor{ID: "s", Read: c.Span{Offset: 2, Length: 8}}
	v, e := content.NewSource(r, "a", d, []c.Span{{Offset: 5, Length: 2}}, 8, 0)
	if e != nil {
		t.Fatal(e)
	}
	var b []byte
	var n int64
	fn := func(x content.Piece) error {
		b = append(b, x.Bytes...)
		if x.State == c.Missing {
			n += x.Length
		}
		return nil
	}
	for _, w := range []c.Span{{}, {Offset: 0, Length: 9}, {Offset: 4, Length: math.MaxInt64}, {Offset: 10, Length: 1}} {
		if err := v.Read(context.Background(), w, fn); !errors.Is(err, c.ErrRange) {
			t.Fatal(err)
		}
	}
	if r.seen != 0 {
		t.Fatal("read during validation")
	}
	if err := v.Read(context.Background(), d.Read, fn); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, []byte{2, 3, 4, 7, 8, 9}) || n != 2 || r.seen != 6 {
		t.Fatalf("%v %d %d", b, n, r.seen)
	}
}
func TestMapped(t *testing.T) {
	v, _ := content.NewSource(bytes.NewReader([]byte("ABCDEF")), "a", c.ViewDescriptor{ID: "a", Read: c.Span{Length: 6}}, nil, 6, 0)
	m, e := content.NewMapped(c.ViewDescriptor{ID: "compound", Read: c.Span{Length: 8}}, []content.Segment{
		{Logical: c.Span{Length: 3}, Parent: v, Physical: 1, State: c.Data},
		{Logical: c.Span{Offset: 3, Length: 2}, State: c.Zero},
		{Logical: c.Span{Offset: 5, Length: 1}, State: c.Missing},
		{Logical: c.Span{Offset: 6, Length: 2}, Parent: v, Physical: 4, State: c.Rebuilt}})
	if e != nil {
		t.Fatal(e)
	}
	for size := int64(1); size <= 8; size++ {
		var b []byte
		var at int64
		for p := int64(0); p < 8; p += size {
			e = m.Read(context.Background(), c.Span{Offset: p, Length: min(size, 8-p)}, func(x content.Piece) error {
				if at != x.Offset {
					t.Error(at, x)
				}
				at = x.End()
				if x.State == c.Missing && len(x.Bytes) != 0 {
					t.Error("unknown became data")
				}
				b = append(b, x.Bytes...)
				return nil
			})
			if e != nil {
				t.Fatal(e)
			}
		}
		if string(b) != "BCD\x00\x00EF" || at != 8 {
			t.Error(b, at)
		}
	}
}

func TestVirtualRunAccounting(t *testing.T) {
	for _, state := range []c.State{c.Missing, c.Zero, c.Unreadable} {
		var spans []c.Extent
		for offset := int64(0); offset < 1<<20; offset += 65536 {
			spans = content.AppendExtent(spans, c.Extent{Span: c.Span{Offset: offset, Length: 65536}, State: state, Reason: "same"})
		}
		if len(spans) != 1 || spans[0].Length != 1<<20 {
			t.Fatal(state, len(spans))
		}
		for _, e := range []c.Extent{{Reason: "other", State: state}, {Reason: "other", SourceID: "a", State: state}, {Reason: "other", SourceID: "a", State: state}} {
			e.Span = c.Span{Offset: spans[len(spans)-1].End(), Length: 1024}
			spans = content.AppendExtent(spans, e)
		}
		if len(spans) != 4 {
			t.Fatal("lost physical boundary or reason")
		}
	}
}
