package history

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Revision identifies a fixed view in a snapshot tree. Two snapshots
// with the same number in different pools, or at different commits,
// are different revisions. Numbers need not increase with ancestry.
type Revision struct {
	Domain string
	ID     string
	At     Stamp
}

func (r Revision) valid() bool {
	return r.Domain != "" && r.ID != "" && r.At.Timeline != "" && f.ValidText(r.Domain, 256) && f.ValidText(r.ID, 256) && f.ValidText(r.At.Timeline, 256)
}

// Branch describes a checked root or a checked parent edge. Only set
// Parent to the zero Revision after proving this revision has no parent.
// An unknown parent relation must be marked Unavailable. Source must
// identify the record used to make the decision. A branch state other
// than Present has no traversable parent.
type Branch struct {
	Ref    Revision
	Parent Revision
	State  State
	Source string
}
type Lineage struct {
	branches map[Revision]Branch
	depth    int
}

// NewLineage verifies every declared edge before any reader is called.
// A missing but explicitly named ancestor is allowed. Looking it up
// will yield Unavailable instead of falling through to a different view.
func NewLineage(ctx context.Context, nodes []Branch, maxDepth int) (*Lineage, error) {
	if ctx == nil || maxDepth < 1 || len(nodes) == 0 {
		return nil, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if len(nodes) > 1<<16 || maxDepth > 1024 {
		return nil, f.ErrBudget
	}
	l := &Lineage{branches: make(map[Revision]Branch, len(nodes)), depth: maxDepth}
	for _, b := range nodes {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if !b.Ref.valid() || b.Source == "" || !f.ValidText(b.Source, 1024) || b.State < Present || b.State > Conflict {
			return nil, f.ErrRange
		}
		if b.Parent != (Revision{}) && (b.State != Present || !b.Parent.valid()) {
			return nil, f.ErrRange
		}
		if _, ok := l.branches[b.Ref]; ok {
			return nil, f.ErrCorrupt
		}
		l.branches[b.Ref] = b
	}
	// Count previously checked suffixes once. Include a missing ancestor
	// in the maximum, so an incomplete graph cannot bypass the depth cap.
	lengths := make(map[Revision]int, len(nodes))
	var path []Revision
	for _, b := range nodes {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if lengths[b.Ref] > 0 {
			continue
		}
		path = path[:0]
		for r := b.Ref; r != (Revision{}); {
			if n := lengths[r]; n != 0 {
				if n < 0 {
					return nil, f.ErrCorrupt
				}
				if len(path)+n > maxDepth {
					return nil, f.ErrBudget
				}
				break
			}
			if len(path) == maxDepth {
				return nil, f.ErrBudget
			}
			lengths[r] = -1
			path = append(path, r)
			r = l.branches[r].Parent
		}
		for i := len(path) - 1; i >= 0; i-- {
			r := path[i]
			lengths[r] = 1 + lengths[l.branches[r].Parent]
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return l, nil
}

// Local names the view actually queried. The record's Order is local to
// that view's timeline. Only Absent allows an ancestor query. A selector
// must return Unavailable for unknown or incomplete local coverage.
type Local[K comparable, V any] struct {
	Ref    Revision
	Record Record[K, V]
}

// Inherited includes the inspected path, starting at the requested view.
// The terminal Ref can be unavailable. Only Present supplies a usable
// Value, even if a reader supplied bytes with another state.
type Inherited[K comparable, V any] struct {
	Local[K, V]
	Path []Branch
}

// Inherit follows the exact parent of the last proven absence. A driver
// must include all identity components in key, scope lookups to the
// requested revision, and enforce any inheritance boundary. Use an
// explicit Present record for a proven zero. Never translate a failed
// read to Absent. A missing revision or exact ErrGap terminates the walk.
func Inherit[K comparable, V any](ctx context.Context, l *Lineage, start Revision, key K, read func(context.Context, Revision, K) (Local[K, V], error)) (Inherited[K, V], error) {
	var empty, answer Inherited[K, V]
	if ctx == nil || l == nil || read == nil || !stable(key) || !start.valid() {
		return empty, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if _, ok := l.branches[start]; !ok {
		return empty, f.ErrRange
	}
	for r := start; r != (Revision{}); {
		if e := ctx.Err(); e != nil {
			return empty, e
		}
		b, ok := l.branches[r]
		if !ok {
			b = Branch{Ref: r, State: Unavailable}
		}
		if len(answer.Path) >= l.depth {
			return empty, f.ErrBudget
		}
		answer.Path = append(answer.Path, b)
		rec := Record[K, V]{Key: key, State: b.State}
		if b.State == Present {
			got, e := read(ctx, r, key)
			if err := ctx.Err(); err != nil {
				return empty, err
			}
			switch e {
			case f.ErrGap:
				rec.State = Unavailable
			case nil:
				rec = got.Record
				if got.Ref != r || !stable(rec.Key) || rec.Key != key || rec.State > Conflict || rec.Order > r.At.Order {
					return empty, f.ErrCorrupt
				}
			default:
				return empty, e
			}
		}
		if rec.State != Present {
			var zero V
			rec.Value = zero
		}
		answer.Local = Local[K, V]{Ref: r, Record: rec}
		if rec.State != Absent || b.Parent == (Revision{}) {
			return answer, nil
		}
		r = b.Parent
	}
	return empty, f.ErrCorrupt
}
