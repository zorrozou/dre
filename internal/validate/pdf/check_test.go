package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func minimal() []byte {
	const obj = "%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n"
	return []byte(obj + "xref\n0 2\n0000000000 65535 f \n0000000009 00000 n \ntrailer\n<< /Size 2 /Root 1 0 R >>\nstartxref\n" + fmt.Sprint(len(obj)) + "\n%%EOF\n")
}
func doc(b []byte, max int64) content.View {
	v, e := content.NewSource(bytes.NewReader(b), "d", c.ViewDescriptor{ID: "d", Read: c.Span{Length: int64(len(b))}}, nil, 11, max)
	if e != nil {
		panic(e)
	}
	return v
}
func TestPDFGrants(t *testing.T) {
	b := minimal()
	n := int64(len(b))
	data := append(bytes.Clone(b), b...)
	q := c.Request{MaxRecord: 2 * n, MaxExpanded: 1000}
	feet := []int64{n - 6, n*2 - 6}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := Check(ctx, doc(data, 0), 0, feet, q); e != context.Canceled {
		t.Fatal(e)
	}
	for _, limit := range []int64{1, 10, 64, 117, 225} {
		if _, e := Check(t.Context(), doc(data, limit), 0, feet, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(limit, e)
		}
	}
	for _, at := range []int64{0, n} {
		m, e := Check(t.Context(), doc(data, 0), at, feet, q)
		if e != nil || len(m) != 1 || m[0].End != at+n || m[0].Result != "structured" || m[0].Revision != 1 {
			t.Fatal(at, e, m)
		}
	}
	for i := int64(1); i < n-1; i++ {
		q.MaxRecord = i
		m, e := Check(t.Context(), doc(data, 0), 0, feet, q)
		if e != nil || len(m) > 1 || len(m) > 0 && (m[0].End > i || m[0].Result == "structured") {
			t.Fatal(i, m, e)
		}
	}
	q.MaxRecord = n - 1
	got, e := Check(t.Context(), doc(data, 0), 0, feet, q)
	if e != nil || len(got) != 1 || got[0].End != n-1 || got[0].Result != "structured" {
		t.Fatal(e, got)
	}
}
func TestPDFStructure(t *testing.T) {
	for _, s := range []string{
		"<< /K (nested \\( () \\)) /B [1 2 3] /C << /Test <d00f> >> /D 2 0 R >>",
		"<< % /Root 2 0 R\n /Root 4 1 R /Test ( /Root 2 0 R ) >>",
	} {
		l := lexer{b: []byte(s)}
		x := l.parse(0)
		if x.kind != "dict" || l.p != len(s) {
			t.Fatal(s, l.p, x.kind)
		}
	}
	for _, s := range []string{"<< /K (x) /K 2 >>", "<< /K [1 2 >>", "<< /K 99999999999999999999999999999 >>", "<< /K (unfinished >>", "<< /K <44zb> >>", "<< /Root 0 0 R >>", "<< /No >>", "<< /K /#10 >>"} {
		l := lexer{b: []byte(s)}
		if l.parse(0).kind != "" {
			t.Fatal(s)
		}
	}
	for _, s := range []string{
		"xref\n0 99999999999\n",
		"xref\n0 1\n0000000001 00001 n\ntrailer << /Size 1 >>",
		"xref\n0 1\n0000000000 00000 f\n0 1\n0000000000 00000 f\ntrailer << /Size 1 >>",
		"2 0 obj << /Type /XRef /Size 3 /W [1 24 2] /Length 3 >> stream\nabc\nendstream\nendobj\n",
	} {
		left := int64(1000)
		if _, _, ok := parseSection([]byte(s), &left); ok {
			t.Fatal(s)
		}
	}
}
func TestPDFPredictors(t *testing.T) {
	for i, raw := range [][]byte{
		{20, 30, 50}, {20, 10, 20}, {10, 10, 20}, {15, 10, 20}, {10, 10, 20},
	} {
		b := append([]byte{0, 10, 20, 30, byte(i)}, raw...)
		y, ok := undoRows(b, 3, 2)
		if !ok || !bytes.Equal(y, []byte{10, 20, 30, 20, 30, 50}) {
			t.Fatal(i, y)
		}
	}
	if _, ok := undoRows([]byte{5, 0}, 1, 1); ok {
		t.Fatal("bad predictor")
	}
}
func FuzzPDF(f *testing.F) {
	f.Add(minimal())
	f.Add([]byte("1 0 obj << /W [1 1 1] /Type /XRef /Length 6 /Size 2 >> stream\n\x00\x00\x00\x01\x09\x00\nendstream\nendobj"))
	f.Add([]byte("<< /Prev 13 /Columns 2 /Root 1 0 R /F [1 0 /X] >>"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 1 || len(b) > 1<<16 {
			return
		}
		l := lexer{b: b}
		l.parse(0)
		budget := int64(1 << 16)
		parseSection(b, &budget)
		if budget < 0 {
			t.Fatal("negative limit")
		}
		var feet []int64
		for i := 0; i+5 <= len(b) && len(feet) < 8; i++ {
			if string(b[i:i+5]) == "%%EOF" {
				feet = append(feet, int64(i))
			}
		}
		m, e := Check(t.Context(), doc(b, 1<<20), 0, feet, c.Request{MaxRecord: 1 << 16, MaxExpanded: 1 << 16})
		if e != nil && !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		for i, x := range m {
			if x.End < 9 || x.End > int64(len(b)) || i > 0 && x.End <= m[i-1].End {
				t.Fatal(m)
			}
		}
	})
}
