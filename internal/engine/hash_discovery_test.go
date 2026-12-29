package engine

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

func TestDiscoveryKeepsFingerprint(t *testing.T) {
	// Nonzero grant, a false marker split by a gap, two start
	// alternatives, a probe at the last allowed byte and a footer.
	raw := []byte("XYZ!abc----XYZ!123:abc!789:XYZ!abc")
	bound := c.Span{Offset: 4, Length: int64(len(raw)) - 7}
	gap := c.Span{Offset: 12, Length: 1}
	drivers := []driver.Driver{{Name: "example", Header: "XYZ", Alternatives: []string{"abc"}, Footer: ":",
		ProbeSize: 6, ProbeMin: 4, Accept: func(b []byte) bool { return len(b) >= 4 }}}
	for _, chunk := range []int64{1, 2, 3, 5, 7, 8, 16, 1024} {
		for _, gaps := range [][]c.Span{nil, {gap}, {bound}} {
			n := bound.Length
			for _, g := range gaps {
				n -= g.Length
			}
			input := func() *content.Source {
				v, e := content.NewSource(bytes.NewReader(raw), "source", c.ViewDescriptor{ID: "data", Read: bound}, gaps, chunk, n)
				if e != nil {
					t.Fatal(e)
				}
				return v
			}
			v := input()
			q := c.Request{Read: bound, Budget: c.Budget{Candidates: 10}, ScanWithHash: true}
			a, b := newMemberChecks(q), newMemberChecks(q)
			d := &hashDiscovery{drivers: drivers, request: q}
			b.discovery = d
			var l, r []c.Span
			before, e := a.fingerprint(t.Context(), "data", input(), &l, nil)
			if e != nil {
				t.Fatal(e)
			}
			after, e := b.fingerprint(t.Context(), "data", v, &r, nil)
			if e != nil || before != after || !slices.Equal(l, r) || !slices.Equal(r, gaps) || n != v.ReadBytes() || !d.complete || d.limit != nil {
				t.Fatal(chunk, gaps, n, v.ReadBytes(), e)
			}
			var control carve.Markers
			if e = control.Extend(t.Context(), input(), bound, 40, q, drivers...); e != nil || !sameListing(control, d.markers) {
				t.Fatal(d.markers, control, e)
			}
			var hits []int64
			if n > 0 {
				hits = []int64{4, 11, 19, 27}
				if len(gaps) > 0 {
					hits = []int64{4, 19, 27}
				}
			}
			if !slices.Equal(d.markers.Groups[0].Headers, hits) {
				t.Fatal(chunk, gaps, d.markers, hits)
			}
			if e = d.read(t.Context(), "data", v, nil, nil); !errors.Is(e, c.ErrCorrupt) {
				t.Fatal(e)
			}
		}
	}
}

func TestObservedInputBoundsAndErrors(t *testing.T) {
	raw := []byte("valid bytes")
	view := c.ViewDescriptor{ID: "v", Read: c.Span{Length: int64(len(raw))}}
	v, err := content.NewSource(bytes.NewReader(raw), "disk", view, nil, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	fail := errors.New("read denied")
	fan := &observedInput{View: v, observe: func(p content.Piece) error { count++; return fail }}
	reject := func(content.Piece) error { t.Fatal("search after error"); return nil }
	if e := fan.Read(t.Context(), c.Span{Length: 2}, reject); !errors.Is(e, c.ErrRange) || count != 0 || v.ReadBytes() != 0 {
		t.Fatal(e)
	}
	if e := fan.Read(t.Context(), view.Read, reject); !errors.Is(e, fail) || count != 1 || v.ReadBytes() != 2 {
		t.Fatal(e)
	}
	if e := fan.Read(t.Context(), view.Read, reject); !errors.Is(e, c.ErrRange) || count != 1 {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d := &hashDiscovery{request: c.Request{ScanWithHash: true}, drivers: []driver.Driver{{Name: "example", Header: "a"}}}
	if e := d.read(ctx, "data", v, nil, reject); !errors.Is(e, context.Canceled) || d.complete || v.ReadBytes() != 2 {
		t.Fatal(e)
	}
}
