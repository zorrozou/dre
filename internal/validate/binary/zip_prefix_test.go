package binary_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func TestZIPPrefixes(t *testing.T) {
	b := stdZIP(5)
	n := int64(len(b))
	both := bytes.Repeat(b, 2)
	ctx := t.Context()
	view := testView(both, 0, 0)
	budget := func() bin.ZIPPrefixBudget {
		return bin.ZIPPrefixBudget{Markers: 2, DirectoryWork: n - 22, Expanded: 60}
	}
	left := budget()
	got, e := bin.ZIPPrefixes(ctx, view, 2*n, 60, &left)
	if e != nil || len(got.Matches) != 1 || got.Matches[0].End != n || got.Gap || got.Limited || got.Rejected || left != (bin.ZIPPrefixBudget{}) {
		t.Fatal(got, e, left)
	}
	left = budget()
	got, e = bin.ZIPPrefixes(ctx, view, n, 59, &left)
	if e != nil || len(got.Matches) != 0 || !got.Limited || left.Expanded != 60 {
		t.Fatal(got, e, left)
	}
	for i := 0; i < 3; i++ {
		left = budget()
		switch i {
		case 0:
			left.Markers--
		case 1:
			left.DirectoryWork--
		case 2:
			left.Expanded--
		}
		got, e = bin.ZIPPrefixes(ctx, view, 2*n, 60, &left)
		if !errors.Is(e, c.ErrBudget) || len(got.Matches) != 0 {
			t.Fatal(i, got, e, left)
		}
	}
	left = budget()
	damaged := bytes.Clone(b)
	damaged[31] ^= 1
	got, e = bin.ZIPPrefixes(ctx, testView(damaged, 0, 0), n, 60, &left)
	if e != nil || len(got.Matches) != 0 || !got.Rejected || left.Expanded != 0 {
		t.Fatal(got, e, left)
	}
	left = budget()
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, e = bin.ZIPPrefixes(cancelled, view, n, 60, &left); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = bin.ZIPPrefixes(ctx, testView(both, 1, 0), n, 60, &left); !errors.Is(e, c.ErrRange) {
		t.Fatal(e)
	}
	if _, e = bin.ZIPPrefixes(ctx, view, n, 60, nil); !errors.Is(e, c.ErrRange) {
		t.Fatal(e)
	}
	if _, e = bin.ZIPPrefixes(ctx, testView(both, 0, 10), n, 60, &left); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
}

func FuzzZIPPrefixBoundary(f *testing.F) {
	for _, n := range []int{1, 2, 7} {
		f.Add(stdZIP(n), uint16(n))
	}
	f.Fuzz(func(t *testing.T, b []byte, shift uint16) {
		if len(b) < 1 || len(b) > 1<<17 {
			return
		}
		// Appending readable padding, another archive, and buried end
		// signatures cannot turn a suffix into a prefix.
		data := append(bytes.Clone(b), bytes.Repeat([]byte{0x55}, int(shift%97))...)
		data = append(data, []byte(bin.ZIPEnd)...)
		data = append(data, b...)
		n := int64(len(data))
		q := c.Request{MaxRecord: n, MaxExpanded: 1 << 20}
		left := bin.ZIPPrefixBudget{Markers: 4096, DirectoryWork: 32 << 20, Expanded: 32 << 20}
		src := testView(data, 0, 0)
		m, e := bin.ZIPPrefixes(t.Context(), src, n, q.MaxExpanded, &left)
		if errors.Is(e, c.ErrBudget) {
			return
		}
		if e != nil {
			t.Fatal(e)
		}
		var ends, want []int64
		for _, hit := range m.Matches {
			if hit.End > n || hit.Result != "passed" || hit.Back <= 0 {
				t.Fatal(hit)
			}
			ends = append(ends, hit.End)
		}
		for i := int64(1); i+22 <= n; i++ {
			if string(data[i:i+4]) != bin.ZIPEnd {
				continue
			}
			r, e := bin.ZIP(t.Context(), src, i, nil, q)
			if e != nil {
				t.Fatal(e)
			}
			for _, hit := range r {
				if hit.Back == i && hit.Result == "passed" {
					want = append(want, hit.End)
				}
			}
		}
		if !slices.Equal(ends, want) {
			t.Fatal(ends, want)
		}
	})
}
