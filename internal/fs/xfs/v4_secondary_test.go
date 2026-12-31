package xfs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A synthetic member for measuring geometry reads only. Unlike the primary
// test, bounded off-stride trial reads are expected here. A body scan, an
// access outside the selected volume or a linear fallback must fail.
type measuredSecondary struct {
	groups, blank            int64
	calls, bytes, unexpected int64
	hits                     map[int64]int
	mutate                   func(int64, int, []byte)
}

func (r *measuredSecondary) ReadAt(b []byte, off int64) (int, error) {
	r.calls++
	if off < 0 || off > r.groups*v4TestStride-int64(len(b)) || len(b) > 512 && off+int64(len(b)) > 1536 || r.calls > r.groups*6+4300 {
		r.unexpected++
		return 0, f.ErrBudget
	}
	r.bytes += int64(len(b))
	clear(b)
	for i := 0; i < len(b); {
		pos := off + int64(i)
		at := pos / 512 * 512
		var sector [512]byte
		if at >= r.blank && at%v4TestStride < 1536 {
			src := measuredV4{groups: r.groups}
			if _, err := src.ReadAt(sector[:], at); err != nil {
				return 0, err
			}
		}
		if r.mutate != nil {
			if r.hits == nil {
				r.hits = make(map[int64]int)
			}
			r.hits[at]++
			r.mutate(at, r.hits[at], sector[:])
		}
		i += copy(b[i:], sector[pos-at:])
	}
	return len(b), nil
}

func (r *measuredSecondary) volume(t testing.TB, gaps ...f.Span) f.Volume {
	t.Helper()
	size := r.groups * v4TestStride
	a, err := f.ReaderView("data", "v1", r, size, gaps)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.NewVolume("one", "1", []f.Member{{ID: "data", Role: "data", Version: "v1", Size: size, View: a}})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func secondaryDriver(t testing.TB) f.Driver {
	t.Helper()
	d, err := (Driver{}).SelectMethods([]string{"v4-secondary"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestV4SecondaryBounds(t *testing.T) {
	d := secondaryDriver(t)
	for _, n := range []int64{4, 8192} {
		for _, blank := range []int64{512, v4TestStride} {
			r := &measuredSecondary{groups: n, blank: blank}
			p, err := d.Probe(t.Context(), r.volume(t))
			reason := "group zero AGF/AGI"
			if blank > 512 {
				reason = "bounded group-count search"
			}
			if err != nil || !p.Matched || p.Unsupported != "" || p.BlockSize != 4096 || !strings.Contains(p.Reason, reason) || !strings.Contains(p.Reason, "secondary set SHA256") {
				t.Fatal(p, err)
			}
			if r.unexpected != 0 || r.calls > 5*n+4120 || r.bytes > 5*n*512+(3<<20) {
				t.Fatal(r)
			}
			fmt.Println("V4 secondary geometry", n, blank, r.calls, r.bytes)
			r = &measuredSecondary{groups: n}
			b, err := d.Probe(t.Context(), r.volume(t, f.Span{Length: blank}))
			if err != nil || r.unexpected != 0 || b != p {
				t.Fatal(p, b, err, r.unexpected, r.calls)
			}
		}
	}
}

func TestV4SecondaryConflicts(t *testing.T) {
	d := secondaryDriver(t)
	ctx := t.Context()
	reject := func(r *measuredSecondary, gaps ...f.Span) {
		t.Helper()
		p, err := d.Probe(ctx, r.volume(t, gaps...))
		if err == nil && p.Matched && p.Unsupported == "" || errors.Is(err, f.ErrBudget) || r.unexpected != 0 {
			t.Fatal(p, err, r)
		}
	}
	reject(&measuredSecondary{groups: 4})
	reject(&measuredSecondary{groups: 4, blank: 512, mutate: func(at int64, _ int, p []byte) {
		if at == 0 {
			p[511] = 1
		}
	}})
	for i := int64(0); i < 4; i++ {
		for j := int64(0); j < 3; j++ {
			target := i*v4TestStride + j*512
			if target == 0 {
				continue
			}
			reject(&measuredSecondary{groups: 4, blank: 512}, f.Span{Offset: target, Length: 1})
			reject(&measuredSecondary{groups: 4, blank: 512, mutate: func(at int64, _ int, p []byte) {
				if at == target {
					if j == 0 {
						p[32] ^= 1
					} else {
						p[11] ^= 1
					}
				}
			}})
		}
	}
	// A credible second AG 1 at half the stride must stop the search,
	// even though the original geometry would provide more confirmations.
	reject(&measuredSecondary{groups: 4, blank: v4TestStride, mutate: func(at int64, _ int, p []byte) {
		shift := v4TestStride / 2
		if at < shift || at >= shift+1536 {
			return
		}
		src := measuredV4{groups: 4}
		if _, err := src.ReadAt(p, at+shift); err != nil {
			t.Fatal(err)
		}
		if at == shift {
			be.PutUint32(p[84:], 1<<18)
			be.PutUint32(p[88:], 8)
			p[124] = 18
		} else {
			be.PutUint32(p[12:], 1<<18)
		}
	}})
	// The seed has changed by the time the declared positions are visited.
	reject(&measuredSecondary{groups: 4, blank: 512, mutate: func(at int64, n int, p []byte) {
		if at == v4TestStride && n >= 2 {
			p[116] ^= 1
		}
	}})
	// A subsequent copy changes only during the last geometry pass.
	reject(&measuredSecondary{groups: 4, blank: 512, mutate: func(at int64, n int, p []byte) {
		if at == 3*v4TestStride && n >= 3 {
			p[116] ^= 1
		}
	}})
	r := &measuredSecondary{groups: 4, blank: 512}
	v := r.volume(t)
	p, open, err := d.(f.PreparedDriver).Prepare(ctx, v)
	if err != nil || open == nil || p.Unsupported != "" {
		t.Fatal(p, err)
	}
	r.mutate = func(at int64, _ int, p []byte) {
		if at == 3*v4TestStride {
			p[116] ^= 1
		}
	}
	if sc, err := open(ctx); sc != nil || !errors.Is(err, f.ErrCorrupt) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	r = &measuredSecondary{groups: 4}
	if _, err := d.Probe(canceled, r.volume(t)); !errors.Is(err, context.Canceled) || r.calls != 0 {
		t.Fatal(err, r.calls)
	}
}
