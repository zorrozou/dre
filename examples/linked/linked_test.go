package linked_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zorrozou/dre/pkg/btree"
)

// The order here is the one on disk. A platform's string sort could
// disagree with the volume, so we enumerate rather than guessing a lookup.
func TestCheckBothDirections(t *testing.T) {
	pages := map[uint64]btree.LinkedPage[int]{
		10: {Level: 2, Keys: []string{"B", "a"}, Children: []uint64{5, 3}},
		5:  {Level: 1, Next: 3, Keys: []string{"B", "c"}, Values: []int{12, 13}},
		3:  {Level: 1, Previous: 5, Keys: []string{"a"}, Values: []int{7}},
	}
	tree := btree.Linked[int]{Root: 10, First: 5, Last: 3, Levels: 2, Records: 3,
		Limits: btree.Limits{Depth: 4, Pages: 64, Keys: 100}, MaxKeyBytes: 8192,
		Read: func(ctx context.Context, id uint64) (btree.LinkedPage[int], error) {
			p, ok := pages[id]
			if !ok {
				return p, btree.ErrUnavailable
			}
			return p, ctx.Err()
		},
	}
	var names string
	emit := func(_ uint64, keys []string, values []int) error {
		names += strings.Join(keys, "")
		return nil
	}
	if err := tree.Walk(t.Context(), emit); err != nil || names != "Bca" {
		t.Fatal(err, names)
	}
	// An index key must identify the first row of its own child.
	pages[10].Keys[1] = "c"
	names = ""
	if e := tree.Walk(t.Context(), emit); !errors.Is(e, btree.ErrInvalid) || names != "" {
		t.Fatal(e, names)
	}
}
