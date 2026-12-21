package history

import (
	"cmp"
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Update gives one authenticated, uniquely ordered revision of a file.
// Size is the complete length after this update, not the write length.
// Reset discards all inheritance before applying Writes. Each write has
// absolute file offsets. Missing bytes must be supplied as a Missing or
// Unreadable run when an update covers them. Never omit a damaged write.
type Update struct {
	At     Stamp
	Owner  f.Key
	Source string
	Size   int64
	Reset  bool
	Writes []f.Run
}

// Portion identifies the original update responsible for a range. Index
// is the index into that update's Writes, or -1 for a barrier or a gap.
// The empty Source denotes an unrecorded span with no known predecessor.
type Portion struct {
	Run    f.Run
	At     Stamp
	Source string
	Index  int
}
type Image struct {
	State     State
	Owner     f.Key
	At        Stamp
	Source    string
	Size      int64
	Fragments []Portion
}

// Runs returns detached mappings suitable for Volume.MapObject.
func (im Image) Runs() []f.Run {
	out := make([]f.Run, len(im.Fragments))
	for i, p := range im.Fragments {
		r := p.Run
		if r.Unit != nil {
			u := *r.Unit
			u.Inputs = slices.Clone(u.Inputs)
			r.Unit = &u
		}
		out[i] = r
	}
	return out
}

type contributor struct{ event, write int }

// ResolveRanges reconstructs one file as of target. Ranks must be comparable
// within w. Drivers authenticate node identities, determine commit order,
// resolve repeated physical copies, and prove any zero fill before calling.
// No update means Absent. A recorded empty file is Present with Size 0.
// Work and memory depend on the record count, never on the file length.
func ResolveRanges(ctx context.Context, w Window, target Stamp, owner f.Key, in []Update) (Image, error) {
	if ctx == nil || w.Timeline == "" || !f.ValidText(w.Timeline, 256) || owner.Volume == "" || owner.Object == "" {
		return Image{}, f.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return Image{}, err
	}
	valid := func(s Stamp) bool { return s.Timeline == w.Timeline && s.Order >= w.Start && s.Order <= w.End }
	if !valid(target) {
		return Image{}, f.ErrRange
	}
	for _, v := range []string{owner.StorageVersion, owner.Volume, owner.Tree, owner.Snapshot, owner.Object, owner.Generation, owner.Stream} {
		if !f.ValidText(v, 1024) {
			return Image{}, f.ErrRange
		}
	}
	if len(in) > 1<<17 {
		return Image{}, f.ErrBudget
	}
	left, inputs := 1<<18, 1<<16
	events := make([]int, 0, len(in))
	seen := make(map[uint64]bool, len(in))
	for i, e := range in {
		if err := ctx.Err(); err != nil {
			return Image{}, err
		}
		if !valid(e.At) || e.Size < 0 || e.Source == "" || !f.ValidText(e.Source, 1024) {
			return Image{}, f.ErrRange
		}
		if e.Owner != owner || seen[e.At.Order] {
			return Image{}, f.ErrCorrupt
		}
		seen[e.At.Order] = true
		if len(e.Writes) > left {
			return Image{}, f.ErrBudget
		}
		left -= len(e.Writes)
		if e.At.Order <= target.Order {
			events = append(events, i)
		}
		spans := make([]f.Span, len(e.Writes))
		for j, r := range e.Writes {
			if err := ctx.Err(); err != nil {
				return Image{}, err
			}
			if !r.Span.Valid() || r.End() > e.Size {
				return Image{}, f.ErrCorrupt
			}
			if r.Unit != nil {
				if len(r.Unit.Inputs) > inputs {
					return Image{}, f.ErrBudget
				}
				inputs -= len(r.Unit.Inputs)
			}
			if _, err := f.SliceRun(r, r.Span); err != nil {
				return Image{}, err
			}
			spans[j] = r.Span
		}
		slices.SortFunc(spans, func(a, b f.Span) int { return cmp.Compare(a.Offset, b.Offset) })
		for j := 1; j < len(spans); j++ {
			if spans[j].Offset < spans[j-1].End() {
				return Image{}, f.ErrCorrupt
			}
		}
	}
	if len(events) == 0 {
		return Image{Owner: owner, State: Absent}, ctx.Err()
	}
	slices.SortFunc(events, func(i, j int) int { return cmp.Compare(in[j].At.Order, in[i].At.Order) })
	last := in[events[0]]
	im := Image{State: Present, Owner: owner, At: last.At, Source: last.Source, Size: last.Size}
	size := last.Size
	if size == 0 {
		return im, ctx.Err()
	}

	// Split at write and EOF boundaries. Process newest first. A successor
	// set skips already owned intervals, including those with damaged data.
	points := []int64{0, size}
	for _, i := range events {
		e := in[i]
		if e.Size < size {
			points = append(points, e.Size)
		}
		for _, r := range e.Writes {
			if r.Offset < size {
				points = append(points, r.Offset, min(size, r.End()))
			}
		}
		if e.Reset {
			break
		}
	}
	slices.Sort(points)
	points = slices.Compact(points)
	next := make([]int, len(points))
	own := make([]contributor, len(points)-1)
	for i := range next {
		next[i] = i
		if i < len(own) {
			own[i] = contributor{-1, -1}
		}
	}
	find := func(i int) int {
		for next[i] != i {
			next[i] = next[next[i]]
			i = next[i]
		}
		return i
	}
	fill := func(start, end int64, c contributor) error {
		if start >= end || start >= size {
			return nil
		}
		at, _ := slices.BinarySearch(points, start)
		for j := find(at); points[j] < end; j = next[j] {
			if err := ctx.Err(); err != nil {
				return err
			}
			own[j] = c
			next[j] = find(j + 1)
		}
		return nil
	}
	for _, i := range events {
		if err := ctx.Err(); err != nil {
			return Image{}, err
		}
		e := in[i]
		for j, r := range e.Writes {
			if err := fill(r.Offset, min(r.End(), size), contributor{i, j}); err != nil {
				return Image{}, err
			}
		}
		// A shorter file at any intermediate rank prevents an old tail from
		// reappearing when a later update grows the file without rewriting it.
		start := e.Size
		if e.Reset {
			start = 0
		}
		if err := fill(start, size, contributor{i, -1}); err != nil {
			return Image{}, err
		}
		if find(0) == len(own) {
			break
		}
	}
	inputs = 1 << 16
	for i := 0; i < len(own); {
		if err := ctx.Err(); err != nil {
			return Image{}, err
		}
		if len(im.Fragments) >= 32768 {
			return Image{}, f.ErrBudget
		}
		c := own[i]
		j := i + 1
		for j < len(own) && own[j] == c {
			j++
		}
		span := f.Span{Offset: points[i], Length: points[j] - points[i]}
		p := Portion{Index: c.write, Run: f.Run{Span: span, State: f.Missing, Reason: "no recorded write"}}
		if c.event >= 0 {
			e := in[c.event]
			p.At, p.Source = e.At, e.Source
			if c.write < 0 {
				p.Run.Reason = "no inherited bytes past prior EOF"
				if e.Reset {
					p.Run.Reason = "inheritance reset"
				}
			} else {
				r := e.Writes[c.write]
				if r.Unit != nil {
					if len(r.Unit.Inputs) > inputs {
						return Image{}, f.ErrBudget
					}
					inputs -= len(r.Unit.Inputs)
				}
				var err error
				p.Run, err = f.SliceRun(r, span)
				if err != nil {
					return Image{}, err
				}
			}
		}
		im.Fragments = append(im.Fragments, p)
		i = j
	}
	if err := ctx.Err(); err != nil {
		return Image{}, err
	}
	return im, nil
}
