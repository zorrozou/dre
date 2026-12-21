package lucene_test

import (
	"bytes"
	"context"
	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/testkit"
	"github.com/zorrozou/dre/internal/validate/lucene"
	"testing"
)

func inspect(t *testing.T, b []byte, gaps []c.Span, q c.Request) []c.Candidate {
	t.Helper()
	ctx := context.Background()
	d := c.ViewDescriptor{ID: "v1", Read: c.Span{Length: int64(len(b))}}
	v, err := content.NewSource(bytes.NewReader(b), "src", d, gaps, 7, 0)
	if err != nil {
		t.Fatal(err)
	}
	ds, _ := driver.Select([]string{"lucene"})
	m, err := carve.Batch(ctx, v, d.Read, 100, ds...)
	if err != nil {
		t.Fatal(err)
	}
	marks := m.Groups[0]
	var out []c.Candidate
	for _, pos := range marks.Headers {
		matches, err := lucene.Check(ctx, v, pos, marks.Footers, 8000)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range matches {
			x, err := catalog.Build(ctx, v, q, "lucene", pos, m, len(matches) > 1)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
	}
	return out
}
func TestGrade(t *testing.T) {
	for _, tc := range []struct {
		name              string
		flip              int
		gap, dir, partial bool
		grade, action     string
	}{
		{"ok", 0, false, false, false, "verified", "complete"},
		{"one bit", 2100, false, false, false, "invalid", "withheld"},
		{"upper word", 4264, false, false, false, "invalid", "withheld"},
		{"algorithm", 4260, false, false, false, "invalid", "withheld"},
		{"gap", 0, true, false, true, "partial", "fragments"},
		{"gap default", 0, true, false, false, "partial", "withheld"},
		{"unknown directory", 0, false, true, true, "verified", "withheld"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := c.Request{AllowPartial: tc.partial}
			if tc.dir {
				q.Directory = "reports"
			}
			var gaps []c.Span
			if tc.gap {
				gaps = []c.Span{{Offset: 2048, Length: 1024}}
			}
			b := testkit.Envelope(4272)
			if tc.flip != 0 {
				b[tc.flip] ^= 1
			}
			a := inspect(t, b, gaps, q)
			if len(a) != 1 || a[0].Grade != tc.grade || a[0].Disposition != tc.action {
				t.Fatal(a)
			}
			if tc.gap && (a[0].Readable != 3248 || len(a[0].Content) != 3) {
				t.Fatal(a)
			}
		})
	}
}
func TestAmbiguousFooter(t *testing.T) {
	b := testkit.Envelope(4272)
	testkit.Seal(b[:512])
	testkit.Seal(b)
	a := inspect(t, b, nil, c.Request{})
	if len(a) != 2 || a[0].Grade != "ambiguous" || a[1].Grade != "ambiguous" || a[0].Disposition != "withheld" {
		t.Fatal(a)
	}
}
func TestFalseHeaderAndEOF(t *testing.T) {
	b := testkit.Envelope(4272)
	a := inspect(t, b[:4271], nil, c.Request{})
	if len(a) != 1 || a[0].Disposition != "withheld" || a[0].Grade != "unverified" {
		t.Fatal(a)
	}
	raw := append(bytes.Clone(b[:64]), b...)
	a = inspect(t, raw, nil, c.Request{})
	if len(a) != 2 || a[0].Grade != "invalid" || a[1].Grade != "verified" || a[1].Region.Offset != 64 {
		t.Fatal(a)
	}
}
