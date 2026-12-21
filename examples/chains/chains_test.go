// Package chains models independently decoded mapping records. The caller
// has already isolated one member, one stream and one point in time.
package chains_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func page(id uint64, runs ...f.ChainExtent) f.ChainPage {
	return f.ChainPage{ID: id, Metadata: f.Span{Offset: 32 + int64(id), Length: 1}, Extents: runs}
}
func data(at, length, physical int64) f.ChainExtent {
	return f.ChainExtent{Span: f.Span{Offset: at, Length: length}, Kind: f.ChainData, Physical: physical}
}

func TestDetachedMappings(t *testing.T) {
	// Both suffixes agree on the two overlapping bytes. The third suffix
	// points at identical content elsewhere. Identity of positions matters.
	disk := []byte(".....plum...XX.....ab...ab...um.............")
	a := page(1, data(0, 4, 5))
	b := page(2, data(2, 2, 7), data(4, 2, 19))
	c := page(3, data(2, 2, 7), data(4, 2, 24))
	d := page(4, data(2, 2, 29), data(4, 2, 12))
	opts := f.ChainLimits{MaxDepth: 2, MaxStates: 3, MaxWork: 2048}
	var accepted []uint64
	stats, err := f.WalkChains(context.Background(), []f.ChainPage{d, c, b, a}, opts, func(chain f.Chain) (bool, error) {
		end := chain.Extents[len(chain.Extents)-1].End()
		if end < 6 {
			return true, nil
		}
		// Never interpret disk contents or construct output paths inside
		// the generic enumerator. The driver checks ranges and the format.
		var buf []byte
		for _, x := range chain.Extents {
			if x.Kind != f.ChainData || x.Physical > int64(len(disk))-x.Length {
				return false, f.ErrRange
			}
			buf = append(buf, disk[x.Physical:x.Physical+x.Length]...)
		}
		if string(buf) == "plumab" {
			accepted = append(accepted, chain.Pages[1])
		}
		return false, nil
	})
	if err != nil || stats.States != 3 || stats.Rejected != 1 || !slices.Equal(accepted, []uint64{2, 3}) {
		t.Fatal(stats, err, accepted)
	}
}

func TestNoImplicitZero(t *testing.T) {
	pages := []f.ChainPage{page(1, data(0, 4, 5)), page(2, data(8, 2, 19))}
	opts := f.ChainLimits{MaxDepth: 2, MaxStates: 2, MaxWork: 2048}
	var last f.Chain
	visit := func(c f.Chain) (bool, error) { last = c; return true, nil }
	a, e := f.WalkChains(context.Background(), pages, opts, visit)
	if e != nil || a.States != 1 || len(last.Pages) != 1 {
		t.Fatal(a, e, last)
	}
	opts.MaxGaps = 1
	opts.MaxGapBytes = 4
	b, e := f.WalkChains(context.Background(), pages, opts, visit)
	if e != nil || b.States != 2 || b.GapBytes != 4 || len(last.Extents) != 3 || last.Extents[1].Kind != f.ChainAssumedZero {
		t.Fatal(b, e, last)
	}
	opts.MaxGapBytes = 3
	if _, e = f.WalkChains(context.Background(), pages, opts, visit); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}
