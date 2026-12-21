package usage

import (
	"cmp"
	"context"
	"slices"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Claim is one physical allocation in a single, fixed view of a filesystem.
// Use the entire allocation, before cropping the last block to file length.
// A nonempty Share is an independent, format-verified identity for exact
// sharing. Neither byte equality nor a physical location proves sharing.
type Claim struct {
	Member string
	f.Span
	Share string
}

// Overlap gives one concrete counterexample per conflicting input claim.
// Index and Other refer to positions in the caller's original slice.
type Overlap struct {
	Index, Other int
	f.Span
}

// FindOverlaps checks one filesystem version at a time. Adjacent spans
// and different member address spaces never collide. Identical, nonempty
// share keys only exempt equal physical intervals, never subranges. Split
// shared extents at independently established boundaries before calling.
// The result follows input order and need not list all conflicting peers.
func FindOverlaps(ctx context.Context, slots []f.Slot, claims []Claim) ([]Overlap, error) {
	if ctx == nil || len(slots) == 0 {
		return nil, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if len(claims) > 1<<20 || len(slots) > 65536 {
		return nil, f.ErrBudget
	}
	limits := make(map[string]int64, len(slots))
	for _, m := range slots {
		if m.ID == "" || !f.ValidText(m.ID, 1024) || m.Size <= 0 || limits[m.ID] != 0 {
			return nil, f.ErrRange
		}
		limits[m.ID] = m.Size
	}
	order := make([]int, len(claims))
	for i, a := range claims {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if len(a.Member) > 1024 || !a.Valid() || !f.ValidText(a.Share, 256) || a.End() > limits[a.Member] {
			return nil, f.ErrRange
		}
		order[i] = i
	}
	slices.SortFunc(order, func(i, j int) int {
		a, b := claims[i], claims[j]
		if a.Member != b.Member {
			return strings.Compare(a.Member, b.Member)
		}
		if a.Offset != b.Offset {
			return cmp.Compare(a.Offset, b.Offset)
		}
		if a.Length != b.Length {
			return cmp.Compare(a.Length, b.Length)
		}
		if a.Share != b.Share {
			return strings.Compare(a.Share, b.Share)
		}
		return cmp.Compare(i, j)
	})
	// Collapse an exact shared group during the sweep. Mark it at most
	// once even when many later intervals fall inside a single large one.
	witness := make([]int, len(order))
	mark := func(from, to, peer int) {
		if witness[order[from]] != 0 {
			return
		}
		for _, idx := range order[from:to] {
			witness[idx] = peer + 1
		}
	}
	far, after := -1, -1
	for i := 0; i < len(order); {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		item := claims[order[i]]
		j := i + 1
		if item.Share != "" {
			for j < len(order) && claims[order[j]] == item {
				j++
			}
		}
		if far < 0 || claims[order[far]].Member != item.Member {
			far, after = i, j
		} else {
			prev := claims[order[far]]
			if prev.End() > item.Offset {
				mark(i, j, order[far])
				mark(far, after, order[i])
			}
			if item.End() > prev.End() {
				far, after = i, j
			}
		}
		i = j
	}
	var out []Overlap
	for i, h := range witness {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if h == 0 {
			continue
		}
		a, b := claims[i], claims[h-1]
		lo, hi := max(a.Offset, b.Offset), min(a.End(), b.End())
		out = append(out, Overlap{Index: i, Other: h - 1, Span: f.Span{Offset: lo, Length: hi - lo}})
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return out, nil
}
