package binary

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func TestZIPPrefixMarkerWindows(t *testing.T) {
	const m = 32768
	scan := func(b []byte, limit int) ([]int64, error) {
		span := c.Span{Length: int64(len(b))}
		v, e := content.NewSource(bytes.NewReader(b), "archive", c.ViewDescriptor{ID: "archive", Read: span}, nil, 17, 0)
		if e != nil {
			t.Fatal(e)
		}
		stream, e := content.NewStream(t.Context(), v, span)
		if e != nil {
			t.Fatal(e)
		}
		hits, gap, e := zipPrefixMarkers(t.Context(), stream, &ZIPPrefixBudget{Markers: limit})
		if gap || e == nil && stream.Position() != int64(len(b)) {
			t.Fatal(gap, e, stream.Position())
		}
		return hits, e
	}
	for i := -4; i <= 4; i++ {
		buf := bytes.Repeat([]byte{0x50}, m*3+6)
		want := []int64{0, m + int64(i), 2*m - 1, 2*m + 3, 3*m + 2}
		for _, at := range want {
			copy(buf[at:], ZIPEnd)
		}
		got, e := scan(buf, len(want))
		if e != nil || !slices.Equal(got, want) {
			t.Fatal(i, got, want, e)
		}
		if got, e = scan(buf, len(want)-1); !errors.Is(e, c.ErrBudget) || len(got) != 0 {
			t.Fatal(i, got, e)
		}
	}
	b := bytes.Repeat([]byte(ZIPEnd), (1<<16)+1)
	if got, e := scan(b[:len(b)-4], 1<<16); e != nil || len(got) != 1<<16 {
		t.Fatal(len(got), e)
	}
	if got, e := scan(b, 1<<20); !errors.Is(e, c.ErrBudget) || len(got) != 0 {
		t.Fatal(len(got), e)
	}
}
