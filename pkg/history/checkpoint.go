package history

import (
	"context"
	"reflect"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Go permits an interface that contains a slice or a map inside a
// comparable type parameter. Equality must be safe and reflexive.
func stable[T comparable](v T) bool { return reflect.ValueOf(&v).Elem().Comparable() && v == v }

// Checkpoint describes one independently verified copy of a committed root.
// T must include every attribute relevant to the interpretation of children
// (including member identity if a checkpoint covers only a single member).
// The copy's location belongs in Source. A source labels one physical copy,
// not a vote. Unsupported or unverified sequence numbers must never be ranked.
type Checkpoint[T comparable] struct {
	At     Stamp
	Source string
	State  State
	Root   T
}

// Pin reports the newest observed rank at or before the requested instant.
// A newer known loss, revocation or conflict does not expose an older root.
// Only Present carries a root. Sources and Unavailable name copies of the
// selected rank, in lexical order, independent of discovery order.
type Pin[T comparable] struct {
	window      Window
	at          Stamp
	state       State
	root        T
	sources     []string
	unavailable []string
}

func (p Pin[T]) Window() Window        { return p.window }
func (p Pin[T]) Stamp() Stamp          { return p.at }
func (p Pin[T]) State() State          { return p.state }
func (p Pin[T]) Root() (T, bool)       { return p.root, p.state == Present }
func (p Pin[T]) Sources() []string     { return slices.Clone(p.sources) }
func (p Pin[T]) Unavailable() []string { return slices.Clone(p.unavailable) }

// Select checks all inputs, including out-of-order replicas, before making
// a decision. A lower target is an explicit different historical view. Stamp
// order is normalized by the filesystem, e.g. after 32-bit sequence wrap.
func Select[T comparable](ctx context.Context, w Window, target Stamp, in []Checkpoint[T]) (Pin[T], error) {
	var out Pin[T]
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if !f.ValidText(w.Timeline, 256) || w.Timeline == "" || w.Start > w.End || target.Timeline != w.Timeline || target.Order < w.Start || target.Order > w.End {
		return out, f.ErrRange
	}
	if len(in) > 1<<16 {
		return out, f.ErrBudget
	}
	type identity struct {
		order  uint64
		source string
	}
	out.window = w
	seen := make(map[identity]bool, len(in))
	found := false
	for _, v := range in {
		if err := ctx.Err(); err != nil {
			return Pin[T]{}, err
		}
		if v.At.Timeline != w.Timeline || v.At.Order < w.Start || v.At.Order > w.End || v.Source == "" || !f.ValidText(v.Source, 256) || v.State < Present || v.State > Unavailable {
			return Pin[T]{}, f.ErrRange
		}
		// A comparable type parameter can contain an interface holding a
		// map or slice. Never permit equality to panic or use NaN as a root.
		if v.State == Present && !stable(v.Root) {
			return Pin[T]{}, f.ErrRange
		}
		key := identity{v.At.Order, v.Source}
		if seen[key] {
			return Pin[T]{}, f.ErrCorrupt
		}
		seen[key] = true
		if v.At.Order <= target.Order && (!found || v.At.Order > out.at.Order) {
			found = true
			out.at = v.At
		}
	}
	if !found {
		out.at = target
		return out, nil
	}
	var root T
	var present, revoked, conflict bool
	for _, v := range in {
		if err := ctx.Err(); err != nil {
			return Pin[T]{}, err
		}
		if v.At != out.at {
			continue
		}
		if v.State == Unavailable {
			out.unavailable = append(out.unavailable, v.Source)
			continue
		}
		out.sources = append(out.sources, v.Source)
		if v.State == Revoked {
			revoked = true
			continue
		}
		if present && root != v.Root {
			conflict = true
		}
		root = v.Root
		present = true
	}
	slices.Sort(out.sources)
	slices.Sort(out.unavailable)
	switch {
	case conflict || present && revoked:
		out.state = Conflict
	case revoked:
		out.state = Revoked
	case present:
		out.state = Present
		out.root = root
	default:
		out.state = Unavailable
	}
	if e := ctx.Err(); e != nil {
		return Pin[T]{}, e
	}
	return out, nil
}

// Snapshot binds address resolution to a chosen commit. It owns no storage
// handle. Callers cannot switch to another order while walking child nodes.
type Snapshot[K comparable, V any] struct {
	index *Index[K, V]
	at    Stamp
}

func Bind[T comparable, K comparable, V any](p Pin[T], ix *Index[K, V]) (Snapshot[K, V], error) {
	if p.state != Present || len(p.sources) == 0 || ix == nil || p.window != ix.window || p.at.Timeline != ix.window.Timeline || p.at.Order < ix.window.Start || p.at.Order > ix.window.End {
		return Snapshot[K, V]{}, f.ErrRange
	}
	return Snapshot[K, V]{index: ix, at: p.at}, nil
}
func (s Snapshot[K, V]) Stamp() Stamp { return s.at }
func (s Snapshot[K, V]) Lookup(ctx context.Context, key K) (Record[K, V], error) {
	return s.index.At(ctx, key, s.at)
}
