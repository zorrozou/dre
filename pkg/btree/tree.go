// Package btree traverses immutable B+ trees with lower-bound separators.
// Drivers decode pages and verify their addresses, generation, checksum,
// owner and on-disk format. Traversal checks ordering and parent fences.
package btree

import (
	"context"
	"errors"
	"sort"
)

var (
	ErrInvalid = errors.New("btree: invalid tree or range")
	ErrLimit   = errors.New("btree: traversal limit")
	// ErrUnavailable may be returned by Read for one isolated missing or bad
	// page. Never use it for cancellation, budget exhaustion or changed input.
	ErrUnavailable = errors.New("btree: page unavailable")
)

// Range contains Start and excludes End. Unbounded permits the largest key.
type Range[K any] struct {
	Start, End K
	Unbounded  bool
}

// Page contains either one value per leaf key or one child per separator.
// Keys must be strictly increasing. An empty root leaf is allowed.
// Read must keep slices and key contents stable during traversal.
type Page[K, R, V any] struct {
	Keys     []K
	Children []R
	Values   []V
}

// Leaf represents a disjoint range of the requested domain. If Gap is
// non-nil, the entire range is unknown, even when there are no returned keys.
type Leaf[K, R, V any] struct {
	Range[K]
	Ref    R
	Keys   []K
	Values []V
	Gap    error
}

type Limits struct {
	Depth int // root counts as one, at most 64
	Pages int // includes attempted reads
	Keys  int // total over all visited pages, including separators
}

// Tree is scoped to one already selected version. Ref may carry a pointer's
// expected generation, level or owner. ID must identify the underlying page
// even if a second reference has different expectations about its contents.
type Tree[K, R, V any] struct {
	Root    R
	Compare func(K, K) int
	ID      func(R) uint64
	Read    func(context.Context, R) (Page[K, R, V], error)
	Limits  Limits
	// AllowGaps applies to Walk only. A root failure always stops traversal.
	AllowGaps bool
}

type traversal[K, R, V any] struct {
	Tree[K, R, V]
	refs      map[uint64]bool
	pages     int
	leafDepth int
	target    *K
	emit      func(Leaf[K, R, V]) error
}

// Walk visits leaves in order. Callbacks may precede a later error. Do not
// publish a complete map or infer holes until the entire walk has succeeded.
func (t Tree[K, R, V]) Walk(ctx context.Context, domain Range[K], emit func(Leaf[K, R, V]) error) error {
	return t.run(ctx, domain, nil, emit)
}

// Lookup reads only the path for key. An absent key on that path returns
// (zero,false,nil). An unreadable page returns an error, never absence.
func (t Tree[K, R, V]) Lookup(ctx context.Context, domain Range[K], key K) (v V, found bool, err error) {
	err = t.run(ctx, domain, &key, func(l Leaf[K, R, V]) error {
		i := sort.Search(len(l.Keys), func(i int) bool { return t.Compare(l.Keys[i], key) >= 0 })
		if i < len(l.Keys) && t.Compare(l.Keys[i], key) == 0 {
			v, found = l.Values[i], true
		}
		return nil
	})
	if err != nil {
		var zero V
		return zero, false, err
	}
	return
}

func (t Tree[K, R, V]) run(ctx context.Context, r Range[K], target *K, emit func(Leaf[K, R, V]) error) error {
	if t.Compare == nil || t.Read == nil || t.ID == nil || emit == nil || !r.Unbounded && t.Compare(r.Start, r.End) >= 0 {
		return ErrInvalid
	}
	if target != nil && (t.Compare(*target, r.Start) < 0 || !r.Unbounded && t.Compare(*target, r.End) >= 0) {
		return ErrInvalid
	}
	if t.Limits.Depth < 1 || t.Limits.Depth > 64 || t.Limits.Pages < 1 || t.Limits.Keys < 1 {
		return ErrLimit
	}
	s := traversal[K, R, V]{Tree: t, refs: map[uint64]bool{t.ID(t.Root): true}, target: target, emit: emit}
	if err := s.visit(ctx, t.Root, r, r.Start, 1); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *traversal[K, R, V]) visit(ctx context.Context, ref R, r Range[K], floor K, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > s.Limits.Depth || s.pages >= s.Limits.Pages {
		return ErrLimit
	}
	s.pages++
	p, err := s.Read(ctx, ref)
	if e := ctx.Err(); e != nil {
		return e
	}
	if err != nil {
		if s.AllowGaps && s.target == nil && depth > 1 && errors.Is(err, ErrUnavailable) {
			return s.emit(Leaf[K, R, V]{Range: r, Ref: ref, Gap: err})
		}
		return err
	}
	n := len(p.Keys)
	if n > s.Limits.Keys {
		return ErrLimit
	}
	s.Limits.Keys -= n
	leaf := len(p.Children) == 0
	if leaf && len(p.Values) != n || !leaf && (len(p.Children) != n || len(p.Values) != 0) || depth > 1 && n == 0 {
		return ErrInvalid
	}
	if n > 0 && (s.Compare(p.Keys[0], floor) < 0 || !r.Unbounded && s.Compare(p.Keys[n-1], r.End) >= 0) {
		return ErrInvalid
	}
	for i := 1; i < n; i++ {
		if i%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if s.Compare(p.Keys[i-1], p.Keys[i]) >= 0 {
			return ErrInvalid
		}
	}
	if leaf {
		if s.leafDepth != 0 && s.leafDepth != depth {
			return ErrInvalid
		}
		s.leafDepth = depth
		return s.emit(Leaf[K, R, V]{Range: r, Ref: ref, Keys: p.Keys, Values: p.Values})
	}
	// Check all sibling references even in a point lookup. A tree may share
	// pages with another root, never across two ranges in the same root.
	for i, child := range p.Children {
		if i%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		next := s.ID(child)
		if s.refs[next] {
			return ErrInvalid
		}
		s.refs[next] = true
	}
	first, end := 0, n
	if s.target != nil {
		first = sort.Search(n, func(i int) bool { return s.Compare(p.Keys[i], *s.target) > 0 }) - 1
		if first < 0 {
			return nil
		}
		end = first + 1
	}
	for i := first; i < end; i++ {
		child := r
		// A key before the first separator is absent. Include that prefix
		// in the first child's interval, conservatively unknown on read loss.
		if i > 0 {
			child.Start = p.Keys[i]
		}
		if i+1 < n {
			child.End = p.Keys[i+1]
			child.Unbounded = false
		}
		if e := s.visit(ctx, p.Children[i], child, p.Keys[i], depth+1); e != nil {
			return e
		}
	}
	return nil
}
