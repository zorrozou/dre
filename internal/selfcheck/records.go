package selfcheck

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/testkit"
)

// Gzip is a stored DEFLATE block for "123456789", with a fixed trailer.
// No implementation under test supplies the expected boundaries or CRC.
func Gzip() []byte {
	return []byte("\x1f\x8b\x08\x00\x00\x00\x00\x00\x00\xff\x01\x09\x00\xf6\xff123456789\x26\x39\xf4\xcb\x09\x00\x00\x00")
}

func check(ctx context.Context, d driver.Driver, b []byte, gaps []c.Span, expanded int64, result string, end int64) error {
	// Put the first literal on a seam of both I/O pieces and scan batches.
	const start = 6
	buf := append(make([]byte, start), b...)
	buf = append(buf, 0x55, 0x11)
	v, e := source(buf, 7, gaps)
	if e != nil {
		return e
	}
	q := c.Request{MaxRecord: 1 << 16, MaxExpanded: expanded}
	var m carve.Markers
	for _, w := range []c.Span{{Length: 7}, {Offset: 7, Length: int64(len(buf)) - 7}} {
		if e = m.Extend(ctx, v, w, 16-m.Count(), q, d); e != nil {
			return e
		}
	}
	if m.Headers() != 1 || !slices.Equal(m.Gaps, gaps) {
		return c.ErrCorrupt
	}
	name, off, hits, e := carve.NewEvaluator(v, q, []driver.Driver{d}, m).Check(ctx, 0)
	if e != nil {
		return e
	}
	if name != d.Name || off != start || len(hits) != 1 || hits[0].Result != result ||
		hits[0].End <= start || hits[0].End > int64(len(buf)) || end > 0 && hits[0].End != end+start {
		return c.ErrCorrupt
	}
	return nil
}

func records(ctx context.Context, reg driver.Registry) (int, string, error) {
	gz, lc := Gzip(), testkit.Envelope(143)
	alteredG, alteredL := slices.Clone(gz), slices.Clone(lc)
	alteredG[len(gz)-8] ^= 1
	alteredL[65] ^= 1
	cases := []struct {
		name     string
		data     []byte
		gap      []c.Span
		expanded int64
		result   string
		end      int64
	}{
		{"gzip", gz, nil, 9, "passed", int64(len(gz))},
		{"gzip", alteredG, nil, 9, "failed", int64(len(gz))},
		{"gzip", gz, []c.Span{{Offset: 22, Length: 2}}, 9, "unbounded", 0},
		{"gzip", gz, nil, 8, "unbounded", 0},
		{"lucene", lc, nil, 9, "passed", 143},
		{"lucene", alteredL, nil, 9, "failed", 143},
		{"lucene", lc, []c.Span{{Offset: 85, Length: 4}}, 9, "unknown", 143},
	}
	for i, t := range cases {
		ds, _, e := reg.Resolve([]string{t.name})
		if e != nil || len(ds) != 1 {
			return i, t.name, c.ErrCorrupt
		}
		if e = check(ctx, ds[0], t.data, t.gap, t.expanded, t.result, t.end); e != nil {
			return i, t.name, e
		}
	}
	return len(cases), "", nil
}
func custom(ctx context.Context, reg driver.Registry) (int, string, error) {
	rule := c.FileRule{Name: "local", Header: "00ff0102", Min: 8, Max: 32, Length: &c.RuleLength{Offset: 4, Width: 4, Order: "big"}}
	ds, _, _, e := reg.ResolveWithRules(nil, []c.FileRule{rule})
	if e != nil || len(ds) != 1 || ds[0].Name != "custom-local" {
		return 0, "custom", c.ErrCorrupt
	}
	b := []byte{0, 255, 1, 2, 0, 0, 0, 9, 0}
	if e = check(ctx, ds[0], b, nil, 32, "prefix", 9); e != nil {
		return 0, "custom", e
	}
	b[7] = 40
	if e = check(ctx, ds[0], b, nil, 32, "unbounded", 4); e != nil {
		return 1, "custom", e
	}
	if _, _, e = reg.Resolve([]string{"custom-local"}); !errors.Is(e, c.ErrGrant) {
		return 2, "custom", c.ErrCorrupt
	}
	return 3, "", nil
}
func limits(ctx context.Context, reg driver.Registry) (int, string, error) {
	w := c.Span{Offset: 2, Length: 6}
	g := c.Span{Offset: 4, Length: 2}
	desc := c.ViewDescriptor{ID: "limited", Read: w}
	data := []byte("xabcd1234")
	v, e := content.NewSource(bytes.NewReader(data), "data", desc, []c.Span{g}, 2, 4)
	if e != nil {
		return 0, "", e
	}
	ignore := func(p content.Piece) error { return nil }
	if e = v.Read(ctx, c.Span{Offset: 1, Length: 3}, ignore); !errors.Is(e, c.ErrRange) || v.ReadBytes() != 0 {
		return 0, "", c.ErrCorrupt
	}
	var got []byte
	var gaps []c.Span
	if e = v.Read(ctx, w, func(p content.Piece) error {
		if p.State == c.Missing && len(p.Bytes) == 0 {
			gaps = append(gaps, p.Span)
		} else if p.State == c.Data {
			got = append(got, p.Bytes...)
		} else {
			return c.ErrCorrupt
		}
		return nil
	}); e != nil {
		return 1, "", e
	}
	if string(got) != "bc23" || !slices.Equal(gaps, []c.Span{g}) || v.ReadBytes() != 4 {
		return 1, "", c.ErrCorrupt
	}
	if e = v.Read(ctx, w, ignore); !errors.Is(e, c.ErrBudget) || v.ReadBytes() != 4 {
		return 2, "", c.ErrCorrupt
	}
	ds, _, e := reg.Resolve([]string{"gzip"})
	if e != nil {
		return 3, "gzip", e
	}
	u, e := source(bytes.Repeat(Gzip(), 2), 7, nil)
	if e != nil {
		return 3, "gzip", e
	}
	if _, e = carve.Batch(ctx, u, u.Descriptor().Read, 1, ds...); !carve.MarkerLimit(e) {
		return 3, "gzip", c.ErrCorrupt
	}
	return 4, "", nil
}
