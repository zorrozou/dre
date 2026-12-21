package catalog

import (
	"bytes"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

func TestReverseBounds(t *testing.T) {
	v, e := content.NewSource(bytes.NewReader(make([]byte, 90)), "data", c.ViewDescriptor{ID: "data", Read: c.Span{Offset: 15, Length: 70}}, nil, 7, 0)
	if e != nil {
		t.Fatal(e)
	}
	q := c.Request{MaxRecord: 60}
	for _, a := range [][4]int64{
		{63, 86, 36, 36}, {63, 63, 40, 40}, {63, 80, 49, 49}, {16, 30, -1, -1}, {54, 80, math.MaxInt64, math.MaxInt64}, {41, 80, 20, 19}, {49, 80, 31, 31}, {49, 78, 31, 60}, {14, 16, 0, 0},
	} {
		_, e = Build(t.Context(), v, q, "zip", a[0], validate.Match{End: a[1], Back: a[2], Anchor: a[3], Result: "structured"}, false)
		if e != c.ErrRange {
			t.Fatal(a, e)
		}
	}
	x, e := Build(t.Context(), v, q, "zip", 49, validate.Match{End: 78, Back: 31, Anchor: 31, Result: "structured"}, false)
	if e != nil || x.Region.Offset != 18 || x.Region.Length != 60 || x.Grade != "structured" {
		t.Fatal(x, e)
	}
}
