package fsdriver

import (
	"cmp"
	"context"
	"math"
	"math/bits"
	"slices"
)

// ChainKind keeps logical holes, physically allocated unwritten ranges
// and optional gap hypotheses distinct. An assumed gap is never an input.
type ChainKind uint8

const (
	ChainData ChainKind = iota + 1
	ChainHole
	ChainUnwritten
	ChainAssumedZero
)

// ChainExtent uses byte offsets in one logical stream and one physical
// address space. A hole has no physical address. Unwritten still has one.
type ChainExtent struct {
	Span
	Physical int64
	Kind     ChainKind
}

// ChainPage describes one independently decoded mapping page. Metadata is
// its physical range. Extents must cover one consecutive logical interval,
// including any holes established by the page itself. Partition the input
// by volume, member, epoch and any known ownership before calling WalkChains.
type ChainPage struct {
	ID       uint64
	Metadata Span
	Extents  []ChainExtent
}

// Chain is a private snapshot of one prefix beginning at logical byte zero.
// Page IDs record the path, even for different paths to an identical map.
type Chain struct {
	Pages   []uint64
	Extents []ChainExtent
}

// ChainLimits applies to the whole search. MaxWork charges selection,
// indexing, overlap checks, copying and physical range checks. Set both gap
// limits to positive values only to explore explicit zero hypotheses.
// Zero limits reject any unknown distance between successive pages.
type ChainLimits struct {
	MaxDepth, MaxStates, MaxWork int
	MaxGaps                      int
	MaxGapBytes                  int64
}

// ChainStats is cumulative, including abandoned branches and failed checks.
// GapBytes counts newly proposed gaps, not zero bytes in final outputs.
type ChainStats struct {
	States, Work, Edges, Rejected, Gaps int
	GapBytes                            int64
}

type chainWalker struct {
	ctx    context.Context
	limits ChainLimits
	stats  ChainStats
	pages  []ChainPage
	high   []int64
	claims []Span
}

func (w *chainWalker) charge(n int) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if n < 0 || n > w.limits.MaxWork-w.stats.Work {
		return ErrBudget
	}
	w.stats.Work += n
	return nil
}

func (p ChainPage) start() int64      { return p.Extents[0].Offset }
func (p ChainPage) end() int64        { return p.Extents[len(p.Extents)-1].End() }
func (x ChainExtent) allocated() bool { return x.Kind == ChainData || x.Kind == ChainUnwritten }

// Bound the size and sort costs even on branches rejected late.
func (w *chainWalker) disjoint(path []int, extents []ChainExtent) (bool, error) {
	count := len(path) + len(extents)
	if err := w.charge(count * (bits.Len(uint(count)) + 1)); err != nil {
		return false, err
	}
	claims := w.claims[:0]
	for _, i := range path {
		claims = append(claims, w.pages[i].Metadata)
	}
	for _, x := range extents {
		if x.allocated() {
			claims = append(claims, Span{Offset: x.Physical, Length: x.Length})
		}
	}
	w.claims = claims
	slices.SortFunc(claims, func(a, b Span) int { return cmp.Compare(a.Offset, b.Offset) })
	for i := 1; i < len(claims); i++ {
		if claims[i-1].End() > claims[i].Offset {
			return false, nil
		}
	}
	return true, w.ctx.Err()
}

// Build a linear-space interval index. A subtree whose greatest end cannot
// extend the current prefix can be skipped regardless of physical distance.
func (w *chainWalker) prepare(input []ChainPage) error {
	if len(input) > 65536 {
		return ErrBudget
	}
	if err := w.charge(len(input) * (bits.Len(uint(len(input))) + 4)); err != nil {
		return err
	}
	w.pages = slices.Clone(input)
	ids := make(map[uint64]bool, len(input))
	total := 0
	for i, p := range w.pages {
		if ids[p.ID] || !p.Metadata.Valid() || len(p.Extents) == 0 {
			return ErrCorrupt
		}
		ids[p.ID] = true
		if len(p.Extents) > 1<<20-total {
			return ErrBudget
		}
		total += len(p.Extents)
		if err := w.charge(len(p.Extents)); err != nil {
			return err
		}
		w.pages[i].Extents = slices.Clone(p.Extents)
		next := p.start()
		for _, x := range p.Extents {
			if !x.Span.Valid() || next != x.Offset {
				return ErrCorrupt
			}
			if x.allocated() {
				if !(Span{Offset: x.Physical, Length: x.Length}).Valid() {
					return ErrCorrupt
				}
			} else if x.Kind != ChainHole || x.Physical != 0 {
				return ErrCorrupt
			}
			next = x.End()
		}
		ok, err := w.disjoint([]int{i}, p.Extents)
		if err != nil {
			return err
		}
		if !ok {
			return ErrCorrupt
		}
	}
	slices.SortFunc(w.pages, func(a, b ChainPage) int {
		if byStart := cmp.Compare(a.start(), b.start()); byStart != 0 {
			return byStart
		}
		if byEnd := cmp.Compare(a.end(), b.end()); byEnd != 0 {
			return byEnd
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(input) > 0 {
		base := 1 << bits.Len(uint(len(input)-1))
		w.high = make([]int64, 2*base)
		for i, p := range w.pages {
			w.high[base+i] = p.end()
		}
		for i := base - 1; i > 0; i-- {
			w.high[i] = max(w.high[2*i], w.high[2*i+1])
		}
	}
	return w.ctx.Err()
}

// Recursion is limited to the height of the index (at most 17 calls).
func (w *chainWalker) first(node, left, right, from int, end, lastStart int64) (int, error) {
	if err := w.charge(1); err != nil {
		return -1, err
	}
	if right <= from || left >= len(w.pages) || w.high[node] <= end || w.pages[left].start() > lastStart {
		return -1, nil
	}
	if right == left+1 {
		return left, nil
	}
	mid := (left + right) / 2
	i, err := w.first(node*2, left, mid, from, end, lastStart)
	if i != -1 || err != nil {
		return i, err
	}
	return w.first(node*2+1, mid, right, from, end, lastStart)
}

// extend compares every overlapping byte range with the entire prefix.
// It only appends to dst. A rejected branch cannot rewrite prior evidence.
func (w *chainWalker) extend(dst, src []ChainExtent, end int64) ([]ChainExtent, bool, error) {
	if err := w.charge(len(src) + bits.Len(uint(len(dst))) + 1); err != nil {
		return dst, false, err
	}
	n := len(dst)
	start := src[0].Offset
	if start > end {
		gap := start - end
		if w.limits.MaxGaps == 0 {
			return dst, false, nil
		}
		if w.stats.Gaps >= w.limits.MaxGaps || gap > w.limits.MaxGapBytes-w.stats.GapBytes {
			return dst, false, ErrBudget
		}
		w.stats.Gaps++
		w.stats.GapBytes += gap
		dst = append(dst, ChainExtent{Span: Span{Offset: end, Length: gap}, Kind: ChainAssumedZero})
	}
	i, _ := slices.BinarySearchFunc(dst[:n], start, func(x ChainExtent, k int64) int { return cmp.Compare(x.End()-1, k) })
	for _, x := range src {
		at := x.Offset
		for at < min(x.End(), end) {
			if err := w.charge(1); err != nil {
				return dst[:n], false, err
			}
			if i >= n {
				return dst[:n], false, ErrCorrupt
			}
			y := dst[i]
			if x.Kind != y.Kind || x.allocated() && x.Physical+(at-x.Offset) != y.Physical+(at-y.Offset) {
				return dst[:n], false, nil
			}
			at = min(x.End(), y.End())
			if at == y.End() {
				i++
			}
		}
		if at < x.End() {
			if x.allocated() {
				x.Physical += at - x.Offset
			}
			x.Length -= at - x.Offset
			x.Offset = at
			dst = append(dst, x)
		}
	}
	return dst, true, nil
}

// WalkChains enumerates all strictly extending, physically disjoint paths
// from zero, in deterministic depth-first order. A false callback result
// prunes descendants of this path alone. Accepting a path never consumes its
// pages. A non-nil error means enumeration is incomplete. A successful walk
// establishes compatibility of ranges only, never common ownership or EOF.
func WalkChains(ctx context.Context, pages []ChainPage, limits ChainLimits, visit func(Chain) (extend bool, err error)) (ChainStats, error) {
	if ctx == nil || visit == nil || limits.MaxDepth < 1 || limits.MaxDepth > 65536 || limits.MaxStates < 1 || limits.MaxWork < 1 ||
		limits.MaxGaps < 0 || limits.MaxGapBytes < 0 || (limits.MaxGaps == 0) != (limits.MaxGapBytes == 0) {
		return ChainStats{}, ErrRange
	}
	w := chainWalker{ctx: ctx, limits: limits}
	if err := w.prepare(pages); err != nil {
		return w.stats, err
	}
	if len(pages) == 0 {
		return w.stats, ctx.Err()
	}
	type frame struct{ next, keep int }
	stack := []frame{{}}
	var path []int
	var runs []ChainExtent
	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		runs = runs[:top.keep]
		path = path[:len(stack)-1]
		end, last := int64(0), int64(0)
		if len(path) > 0 {
			end = runs[len(runs)-1].End()
			last = end
			if limits.MaxGaps > 0 {
				last = math.MaxInt64
			}
		}
		index, err := w.first(1, 0, len(w.high)/2, top.next, end, last)
		if err != nil {
			return w.stats, err
		}
		if index < 0 {
			stack = stack[:len(stack)-1]
			continue
		}
		top.next = index + 1
		w.stats.Edges++
		next, ok, err := w.extend(runs, w.pages[index].Extents, end)
		if err != nil {
			return w.stats, err
		}
		if !ok {
			w.stats.Rejected++
			continue
		}
		path = append(path, index)
		ok, err = w.disjoint(path, next)
		if err != nil {
			return w.stats, err
		}
		if !ok {
			w.stats.Rejected++
			continue
		}
		if len(path) > limits.MaxDepth || w.stats.States >= limits.MaxStates {
			return w.stats, ErrBudget
		}
		if err = w.charge(len(next) + len(path)); err != nil {
			return w.stats, err
		}
		w.stats.States++
		ids := make([]uint64, len(path))
		for i, idx := range path {
			ids[i] = w.pages[idx].ID
		}
		more, err := visit(Chain{Pages: ids, Extents: slices.Clone(next)})
		if err != nil {
			return w.stats, err
		}
		if err = ctx.Err(); err != nil {
			return w.stats, err
		}
		runs = next
		if more {
			stack = append(stack, frame{keep: len(runs)})
		}
	}
	return w.stats, ctx.Err()
}
