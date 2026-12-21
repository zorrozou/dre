package btree

import (
	"cmp"
	"context"
)

// LinkedPage is an immutable B+ tree node with bidirectional siblings.
// Level counts upward from 1 (leaf). Index keys are exact copies of each
// child's first leaf key. Zero denotes an absent link and cannot be a page.
// Keys contain the canonical on-disk identity, not display strings.
type LinkedPage[V any] struct {
	Previous, Next uint64
	Level          int
	Keys           []string
	Children       []uint64
	Values         []V
}

// Linked cross-checks a complete sibling chain against a rooted index.
// It supports enumeration even when the volume's collation is unavailable.
// Without Less it proves structural order only, never semantic sorting,
// case folding, normalization or permission to perform a binary search.
// Read must return immutable slices that remain valid throughout Walk.
type Linked[V any] struct {
	Root, First, Last uint64
	Levels, Records   int
	Limits            Limits
	MaxKeyBytes       int
	Read              func(context.Context, uint64) (LinkedPage[V], error)
	Less              func(string, string) bool
}

type linkRef struct {
	page    uint64
	level   int
	minimum string
}

// Walk publishes no leaves until both traversals agree. Pages and keys
// count once, including index nodes. The caller is responsible for page
// byte budgets and format-specific allocation and checksum validation.
func (t Linked[V]) Walk(ctx context.Context, emit func(id uint64, keys []string, values []V) error) error {
	if ctx == nil || emit == nil || t.Read == nil || t.Records < 0 || t.Levels < 0 || t.Limits.Depth < 1 || t.Limits.Depth > 64 || t.Limits.Keys <= 0 || t.Limits.Pages <= 0 || t.MaxKeyBytes < 1 {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.Levels > t.Limits.Depth || t.Records > t.Limits.Keys {
		return ErrLimit
	}
	if t.Records == 0 {
		if t.Root != 0 || t.First != 0 || t.Last != 0 || t.Levels != 0 {
			return ErrInvalid
		}
		return nil
	}
	if t.Root == 0 || t.First == 0 || t.Last == 0 || t.Levels == 0 {
		return ErrInvalid
	}
	leaves := map[uint64]LinkedPage[V]{}
	ranks := map[string]int{}
	var chain []uint64
	bytesLeft := t.MaxKeyBytes
	keysLeft := t.Limits.Keys
	pagesLeft := t.Limits.Pages
	read := func(id uint64, level int) (LinkedPage[V], error) {
		var zero LinkedPage[V]
		if e := ctx.Err(); e != nil {
			return zero, e
		}
		if id == 0 || level <= 0 {
			return zero, ErrInvalid
		}
		if pagesLeft == 0 {
			return zero, ErrLimit
		}
		pagesLeft--
		node, err := t.Read(ctx, id)
		if e := ctx.Err(); e != nil {
			return zero, e
		}
		if err != nil {
			return zero, err
		}
		n := len(node.Keys)
		if node.Level != level || n == 0 || level == 1 && (n != len(node.Values) || len(node.Children) != 0) || level != 1 && (n != len(node.Children) || len(node.Values) != 0) {
			return zero, ErrInvalid
		}
		if n > keysLeft {
			return zero, ErrLimit
		}
		keysLeft -= n
		for _, k := range node.Keys {
			if len(k) == 0 {
				return zero, ErrInvalid
			}
			if len(k) > bytesLeft {
				return zero, ErrLimit
			}
			bytesLeft -= len(k)
		}
		return node, nil
	}
	var last uint64
	var prevKey string
	for id := t.First; id != 0; {
		if _, ok := leaves[id]; ok {
			return ErrInvalid
		}
		p, err := read(id, 1)
		if err != nil {
			return err
		}
		if p.Previous != last || len(p.Keys) > t.Records-len(ranks) {
			return ErrInvalid
		}
		for _, k := range p.Keys {
			if e := ctx.Err(); e != nil {
				return e
			}
			if _, ok := ranks[k]; ok || prevKey != "" && t.Less != nil && !t.Less(prevKey, k) {
				return ErrInvalid
			}
			ranks[k] = len(ranks)
			prevKey = k
		}
		leaves[id] = p
		chain = append(chain, id)
		last, id = id, p.Next
	}
	if last != t.Last || len(ranks) != t.Records {
		return ErrInvalid
	}
	// Use leaf ordinals as a strict ordering for the existing bounded
	// traversal, then require exact lower separators and matching neighbors.
	previous := make([]uint64, t.Levels+1)
	next := make([]uint64, t.Levels+1)
	tr := Tree[int, linkRef, V]{
		Root: linkRef{page: t.Root, level: t.Levels}, ID: func(r linkRef) uint64 { return r.page },
		Compare: cmp.Compare[int], Limits: t.Limits,
	}
	tr.Read = func(ctx context.Context, r linkRef) (Page[int, linkRef, V], error) {
		var out Page[int, linkRef, V]
		p, cached := leaves[r.page]
		if r.level == 1 && !cached || cached && r.level != 1 {
			return out, ErrInvalid
		}
		if !cached {
			var err error
			p, err = read(r.page, r.level)
			if err != nil {
				return out, err
			}
		}
		if r.minimum != "" && p.Keys[0] != r.minimum || p.Previous != previous[r.level] || p.Previous != 0 && next[r.level] != r.page {
			return out, ErrInvalid
		}
		previous[r.level] = r.page
		next[r.level] = p.Next
		out.Keys = make([]int, len(p.Keys))
		for i, k := range p.Keys {
			rank, ok := ranks[k]
			if !ok {
				return out, ErrInvalid
			}
			out.Keys[i] = rank
			if r.level > 1 {
				if p.Children[i] == 0 {
					return out, ErrInvalid
				}
				out.Children = append(out.Children, linkRef{page: p.Children[i], level: r.level - 1, minimum: k})
			}
		}
		out.Values = p.Values
		return out, nil
	}
	count := 0
	err := tr.Walk(ctx, Range[int]{End: t.Records}, func(leaf Leaf[int, linkRef, V]) error {
		if count >= len(chain) || leaf.Ref.page != chain[count] {
			return ErrInvalid
		}
		count++
		return nil
	})
	if err != nil {
		return err
	}
	if count != len(chain) {
		return ErrInvalid
	}
	for level := 1; level <= t.Levels; level++ {
		if previous[level] == 0 || next[level] != 0 {
			return ErrInvalid
		}
	}
	for _, id := range chain {
		if e := ctx.Err(); e != nil {
			return e
		}
		p := leaves[id]
		if err := emit(id, p.Keys, p.Values); err != nil {
			return err
		}
	}
	return ctx.Err()
}
