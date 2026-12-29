package binary_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/validate"
)

func originals() map[string][]byte {
	pic := image.NewRGBA(image.Rect(0, 0, 17, 15))
	for i := range pic.Pix {
		pic.Pix[i] = byte(37 * i)
	}
	var j, p, g bytes.Buffer
	if e := jpeg.Encode(&j, pic, &jpeg.Options{Quality: 91}); e != nil {
		panic(e)
	}
	if e := png.Encode(&p, pic); e != nil {
		panic(e)
	}
	palette := color.Palette{color.Black, color.White}
	a := image.NewPaletted(pic.Rect, palette)
	b := image.NewPaletted(pic.Rect, palette)
	for i := range b.Pix {
		b.Pix[i] = 1
	}
	if e := gif.EncodeAll(&g, &gif.GIF{Image: []*image.Paletted{a, b}, Delay: []int{2, 3}}); e != nil {
		panic(e)
	}
	return map[string][]byte{"jpeg": j.Bytes(), "png": p.Bytes(), "gif": g.Bytes()}
}
func TestPictureBounds(t *testing.T) {
	for name, b := range originals() {
		rules, e := driver.Select([]string{name})
		if e != nil {
			t.Fatal(e)
		}
		d := rules[0]
		data := bytes.Repeat(b, 2)
		q := c.Request{MaxRecord: 1 << 20}
		src := func(n int64) content.View {
			v, e := content.NewSource(bytes.NewReader(data), "data", c.ViewDescriptor{ID: "data", Read: c.Span{Length: int64(len(data))}}, nil, 17, n)
			if e != nil {
				t.Fatal(e)
			}
			return v
		}
		for _, n := range []int64{1, 8, 14} {
			if _, e = d.Check(t.Context(), src(n), 0, nil, q); !errors.Is(e, c.ErrBudget) {
				t.Fatal(name, n, e)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e = d.Check(ctx, src(0), 0, nil, q); e != context.Canceled {
			t.Fatal(e)
		}
		for _, off := range []int64{0, int64(len(b))} {
			x, e := d.Check(t.Context(), src(0), off, nil, q)
			grade := "structured"
			if name == "png" {
				grade = "passed"
			}
			if e != nil || len(x) != 1 || x[0].Result != grade || x[0].End != off+int64(len(b)) {
				t.Fatal(name, x, e)
			}
		}
		// Every prefix lacks the expected final marker, even inside compressed data.
		for n := 1; n < len(b); n++ {
			q.MaxRecord = int64(n)
			x, e := d.Check(t.Context(), src(0), 0, nil, q)
			if e != nil || len(x) > 1 || len(x) == 1 && (x[0].End > int64(n) || x[0].Result == "structured" || x[0].Result == "passed") {
				t.Fatal(name, n, e, x)
			}
		}
	}
}
func FuzzPicture(f *testing.F) {
	rules, e := driver.Select([]string{"jpeg", "png", "gif"})
	if e != nil {
		f.Fatal(e)
	}
	seed := originals()
	for i, d := range rules {
		f.Add(byte(i), seed[d.Name], uint16(65535), uint16(0))
		if d.Name == "jpeg" {
			mp, first := jpegSet()
			f.Add(byte(i), mp, uint16(len(mp)), uint16(0))
			f.Add(byte(i), mp, uint16(len(mp)), uint16(first+1))
		}
	}
	f.Fuzz(func(t *testing.T, key byte, b []byte, n, gap uint16) {
		if len(b) > 4096 {
			return
		}
		d := rules[int(key)%len(rules)]
		start := int64(7)
		data := make([]byte, 7+max(16, len(b)))
		copy(data[7:], b)
		copy(data[7:], d.Header)
		span := c.Span{Offset: start, Length: int64(len(data) - 7)}
		var gaps []c.Span
		if gap > 0 && int64(gap) <= span.Length {
			gaps = []c.Span{{Offset: start + int64(gap) - 1, Length: 1}}
		}
		v, e := content.NewSource(bytes.NewReader(data), "data", c.ViewDescriptor{ID: "data", Read: span}, gaps, 31, 0)
		if e != nil {
			t.Fatal(e)
		}
		q := c.Request{MaxRecord: 1 + int64(n)}
		matches, e := d.Check(t.Context(), v, start, nil, q)
		if e != nil || len(matches) > 2 || len(matches) > 1 && (d.Name != "jpeg" || matches[1].Codec != "jpeg-mpf" || validate.Alternatives(matches)) {
			t.Fatal(e, matches)
		}
		for _, m := range matches {
			if m.End <= start || m.End > span.End() || m.End-start > q.MaxRecord || m.Reason == "" || m.Codec == "" {
				t.Fatal(d.Name, m)
			}
			if d.Name == "jpeg" && m.Bounded() && len(gaps) > 0 && gaps[0].Offset < m.End {
				t.Fatal("record spans an unreadable byte", m)
			}
			if m.Result == "passed" && (d.Name != "png" || len(gaps) > 0 && gaps[0].Offset < m.End) {
				t.Fatal("unexpected checksum grade", m)
			}
		}
	})
}
