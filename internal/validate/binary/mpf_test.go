package binary_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/validate"
)

func jpegSet() ([]byte, int) {
	b := originals()["jpeg"]
	// Independent little-endian directory immediately after SOI.
	app := make([]byte, 90)
	copy(app, "\xff\xe2\x00\x58MPF\x00II*\x00\x08\x00\x00\x00\x03\x00")
	copy(app[18:], "\x00\xb0\x07\x00\x04\x00\x00\x000100")
	copy(app[30:], "\x01\xb0\x04\x00\x01\x00\x00\x00\x02")
	copy(app[42:], "\x02\xb0\x07\x00\x20\x00\x00\x00\x32")
	n := len(b) + len(app)
	binary.LittleEndian.PutUint32(app[58:], 0x030000)
	binary.LittleEndian.PutUint32(app[62:], uint32(n))
	binary.LittleEndian.PutUint32(app[78:], uint32(len(b)))
	binary.LittleEndian.PutUint32(app[82:], uint32(n-10))
	result := append([]byte{255, 216}, app...)
	result = append(result, b[2:]...)
	return append(result, b...), n
}

func TestMultiPictureWindows(t *testing.T) {
	d, e := driver.Select([]string{"jpeg"})
	if e != nil {
		t.Fatal(e)
	}
	pic, first := jpegSet()
	const start int64 = 9
	data := append(make([]byte, start), pic...)
	// A following JPEG is not part of the set.
	data = append(data, pic[first:]...)
	src := func(budget int64) content.View {
		desc := c.ViewDescriptor{ID: "data", Read: c.Span{Offset: start, Length: int64(len(data)) - start}}
		v, e := content.NewSource(bytes.NewReader(data), "data", desc, nil, 257, budget)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	check := func(ctx context.Context, limit int, budget int64) ([]validate.Match, error) {
		return d[0].Check(ctx, src(budget), start, nil, c.Request{MaxRecord: int64(limit)})
	}
	for n := 1; n <= len(data); n++ {
		hits, e := check(t.Context(), n, 0)
		if e != nil || validate.Alternatives(hits) {
			t.Fatal(n, hits, e)
		}
		count := 0
		for _, m := range hits {
			if m.End > start+int64(n) {
				t.Fatal(n, m)
			}
			if m.Bounded() {
				count++
			}
		}
		want := 0
		if n >= first {
			want = 1
		}
		if n >= len(pic) {
			want = 2
		}
		if count != want || want >= 1 && hits[0].End != start+int64(first) ||
			want == 2 && (hits[1].End != start+int64(len(pic)) || hits[1].MemberEnd != hits[0].End || hits[1].Result != "structured") {
			t.Fatal(n, hits)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = check(ctx, len(pic), 0); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	// Let the first pass read through EOF. There is no budget left
	// for independent frame checks. Never report success in that case.
	if _, e = check(t.Context(), len(pic), int64(len(pic)+4)); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
}
