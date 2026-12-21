package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestBlockEvidenceBoundaries(t *testing.T) {
	const length = 8193
	opts := f.BlockOptions{Sizes: []int64{1024, 4096}, MaxCandidates: 1}
	a := c.BlockEvidence{BlockSize: 1024, ReadablePages: 8, TrailingBytes: 1, Basis: "no size match"}
	b := c.BlockEvidence{BlockSize: 4096, ReadablePages: 2, TrailingBytes: 1, Basis: "matched one", Markers: 1, Pages: 1, Roots: 1, CheckedRoots: 1, Hits: 1, CheckedBytes: 25,
		Examples: []c.BlockExample{{Offset: 4096, PageSHA256: strings.Repeat("4", 64)}}}
	run := func(ctx context.Context, rows []c.BlockEvidence, complete bool, selected int64, want error) {
		t.Helper()
		got, err := classifyBlocks(ctx, opts, length, rows, complete)
		if !errors.Is(err, want) || want != nil && got != nil {
			t.Fatalf("rows %+v decision %+v error %v, want %v", rows, got, err, want)
		}
		if err == nil && (got.Selected != selected || !slices.Equal(got.Matching, []int64{4096}) || (selected == 0) != (got.Selection == "incomplete")) {
			t.Fatalf("unexpected decision %+v", got)
		}
	}
	ctx := t.Context()
	pair := []c.BlockEvidence{a, b}
	run(ctx, pair, true, 4096, nil)
	run(ctx, pair, false, 0, nil)
	missing := a
	missing.ReadablePages--
	missing.MissingPages++
	run(ctx, []c.BlockEvidence{missing, b}, true, 0, nil)
	for _, damaged := range [][]c.BlockEvidence{nil, {a}, {b, a}, {a, a}, {a, b, b}} {
		run(ctx, damaged, true, 0, c.ErrCorrupt)
	}
	for _, change := range []func(*c.BlockEvidence){
		func(r *c.BlockEvidence) { r.MissingPages = -1 },
		func(r *c.BlockEvidence) { r.ReadablePages-- },
		func(r *c.BlockEvidence) { r.TrailingBytes = 0 },
		func(r *c.BlockEvidence) { r.Markers = 3 },
		func(r *c.BlockEvidence) { r.Pages = 2 },
		func(r *c.BlockEvidence) { r.Rejected = 1 },
		func(r *c.BlockEvidence) { r.CheckedBytes = 0 },
		func(r *c.BlockEvidence) { r.Basis = "" },
		func(r *c.BlockEvidence) { r.Examples = nil },
		func(r *c.BlockEvidence) { r.Examples[0].Offset = 4112 },
		func(r *c.BlockEvidence) { r.Examples[0].Offset = 8192 },
		func(r *c.BlockEvidence) { r.Examples[0].PageSHA256 = "bad" },
		func(r *c.BlockEvidence) {
			r.Markers = 2
			r.Pages = 2
			r.Roots = 2
			r.CheckedRoots = 2
			r.Examples = append(r.Examples, r.Examples[0])
		},
	} {
		z := b
		z.Examples = slices.Clone(z.Examples)
		change(&z)
		run(ctx, []c.BlockEvidence{a, z}, true, 0, c.ErrCorrupt)
	}
	more := b
	more.BlockSize = 1024
	more.ReadablePages = 8
	run(ctx, []c.BlockEvidence{more, b}, true, 0, c.ErrBudget)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	run(canceled, pair, true, 0, context.Canceled)
}
