// A synthetic composite-key index, not an on-disk filesystem decoder.
package trees_test

import (
	"cmp"
	"context"
	"errors"
	b "github.com/zorrozou/dre/pkg/btree"
	"testing"
)

type key struct {
	Object uint64
	Kind   uint8
	Offset uint64
}
type edge struct{ Block, Generation uint64 }
type page = b.Page[key, edge, string]

func order(a, b key) int {
	return cmp.Or(cmp.Compare(a.Object, b.Object), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Offset, b.Offset))
}

func TestSameObjectInSeparateRoots(t *testing.T) {
	k := key{42, 1, 0}
	next := key{42, 2, 0}
	shared := edge{5, 9}
	pages := map[edge]page{
		{1, 10}: {Keys: []key{k, next}, Children: []edge{{3, 10}, shared}},
		{2, 11}: {Keys: []key{k, next}, Children: []edge{{4, 11}, shared}},
		{3, 10}: {Keys: []key{k}, Values: []string{"earlier"}},
		{4, 11}: {Keys: []key{k}, Values: []string{"later"}},
		shared:  {Keys: []key{next}, Values: []string{"same"}},
	}
	tree := b.Tree[key, edge, string]{
		Compare: order, ID: func(r edge) uint64 { return r.Block },
		Limits: b.Limits{Depth: 3, Pages: 16, Keys: 32},
		Read: func(_ context.Context, r edge) (page, error) {
			p, ok := pages[r]
			if !ok {
				return page{}, b.ErrUnavailable
			}
			return p, nil
		},
	}
	span := b.Range[key]{Unbounded: true}
	ctx := context.Background()
	for root, expected := range map[edge]string{{1, 10}: "earlier", {2, 11}: "later"} {
		tree.Root = root
		if v, ok, e := tree.Lookup(ctx, span, k); !ok || e != nil || v != expected {
			t.Fatal(root, v, ok, e)
		}
		if v, ok, e := tree.Lookup(ctx, span, next); !ok || e != nil || v != "same" {
			t.Fatal(root, v, ok, e)
		}
	}
	tree.Root = edge{1, 10}
	pages[tree.Root].Children[0].Generation = 11
	if _, ok, e := tree.Lookup(ctx, span, k); ok || !errors.Is(e, b.ErrUnavailable) {
		t.Fatal(ok, e)
	}
}
