// Package history selects a complete metadata version as of a validated
// commit. Drivers validate the transaction stream and translate native
// identifiers (including wrapping counters) to increasing ranks first.
package history

import (
	"context"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/usage"
)

type Stamp = usage.Stamp

// Window bounds one uninterrupted interval of commits from one source.
// Start and End are inclusive. Gaps in the journal require separate windows.
type Window struct {
	Timeline   string
	Start, End uint64
}

type State uint8

const (
	Absent State = iota
	Present
	Revoked
	Unavailable
	Conflict
)

// Record contains a complete, already authenticated version reference or
// an explicit barrier. Delta records must be materialized by the driver.
// References must be immutable for the lifetime of the index.
type Record[K comparable, V any] struct {
	Key   K
	Order uint64
	State State
	Value V
}

type Index[K comparable, V any] struct {
	window Window
	items  map[K][]Record[K, V]
}

// New copies records by value. Equal ranks on the same key are ambiguous,
// even when an input was supplied twice. Never fall back past a barrier.
func New[K comparable, V any](ctx context.Context, w Window, in []Record[K, V]) (*Index[K, V], error) {
	if w.Timeline == "" || !f.ValidText(w.Timeline, 256) || w.Start > w.End {
		return nil, f.ErrRange
	}
	if len(in) > 1<<20 {
		return nil, f.ErrBudget
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	ix := &Index[K, V]{window: w, items: make(map[K][]Record[K, V])}
	for _, r := range in {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if !stable(r.Key) || r.Order < w.Start || r.Order > w.End || r.State < Present || r.State > Unavailable {
			return nil, f.ErrRange
		}
		if r.State != Present {
			var zero V
			r.Value = zero
		}
		ix.items[r.Key] = append(ix.items[r.Key], r)
	}
	for _, items := range ix.items {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if len(items) > 1 {
			sort.Slice(items, func(i, j int) bool { return items[i].Order < items[j].Order })
		}
	}
	return ix, ctx.Err()
}

// At returns the last record at or before at. Only Present has a usable
// value. Later releases never change an earlier question. They can still
// invalidate payload ownership, which is checked separately by the caller.
func (ix *Index[K, V]) At(ctx context.Context, key K, at Stamp) (Record[K, V], error) {
	var empty Record[K, V]
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if ix == nil || !stable(key) || at.Timeline != ix.window.Timeline || at.Order < ix.window.Start || at.Order > ix.window.End {
		return empty, f.ErrRange
	}
	items := ix.items[key]
	i := sort.Search(len(items), func(i int) bool { return items[i].Order > at.Order })
	if i == 0 {
		return Record[K, V]{Key: key, State: Absent}, nil
	}
	answer := items[i-1]
	if i > 1 && items[i-2].Order == answer.Order {
		return Record[K, V]{Key: key, Order: answer.Order, State: Conflict}, nil
	}
	return answer, nil
}
