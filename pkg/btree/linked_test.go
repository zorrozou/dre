package btree

import (
	"context"
	"errors"
	"testing"
)

func linkedDemo() (Linked[int], map[uint64]LinkedPage[int]) {
	m := map[uint64]LinkedPage[int]{
		8: {Level: 3, Keys: []string{"a", "e"}, Children: []uint64{7, 6}},
		7: {Level: 2, Next: 6, Keys: []string{"a", "c"}, Children: []uint64{1, 3}},
		6: {Level: 2, Previous: 7, Keys: []string{"e"}, Children: []uint64{4}},
		1: {Level: 1, Next: 3, Keys: []string{"a", "b"}, Values: []int{1, 2}},
		3: {Level: 1, Previous: 1, Next: 4, Keys: []string{"c", "d"}, Values: []int{3, 4}},
		4: {Level: 1, Previous: 3, Keys: []string{"e", "f"}, Values: []int{5, 6}},
	}
	return Linked[int]{Root: 8, First: 1, Last: 4, Levels: 3, Records: 6, Limits: Limits{Depth: 3, Pages: 6, Keys: 11}, MaxKeyBytes: 11,
		Read: func(ctx context.Context, id uint64) (LinkedPage[int], error) {
			p, ok := m[id]
			if !ok {
				return p, ErrUnavailable
			}
			return p, nil
		},
		Less: func(a, b string) bool { return a < b },
	}, m
}

func TestLinkedVerify(t *testing.T) {
	tree, _ := linkedDemo()
	visits := 0
	emit := func(id uint64, keys []string, vals []int) error {
		for _, v := range vals {
			visits++
			if v != visits {
				t.Fatal(v, visits)
			}
		}
		return nil
	}
	if e := tree.Walk(t.Context(), emit); e != nil || visits != 6 {
		t.Fatal(e, visits)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := tree.Walk(ctx, emit); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if e := tree.Walk(t.Context(), func(uint64, []string, []int) error { return context.Canceled }); e != context.Canceled {
		t.Fatal(e)
	}
	for _, field := range []string{"head", "tail", "count", "depth", "budget", "keys", "pages", "opaque", "cycle", "missing", "back", "next", "order", "separator", "duplicate", "alias", "unreachable", "root", "zero", "shape", "levels", "leaf", "parent"} {
		t.Run(field, func(t *testing.T) {
			x, m := linkedDemo()
			switch field {
			case "head":
				x.First = 3
			case "tail":
				x.Last = 1
			case "count":
				x.Records++
			case "depth":
				x.Limits.Depth--
			case "budget":
				x.MaxKeyBytes--
			case "keys":
				x.Limits.Keys--
			case "pages":
				x.Limits.Pages--
			case "opaque":
				x.Less = nil
				m[3].Keys[0] = "a"
			case "cycle":
				p := m[4]
				p.Next = 1
				m[4] = p
			case "missing":
				delete(m, 6)
			case "back":
				p := m[3]
				p.Previous = 4
				m[3] = p
			case "next":
				p := m[7]
				p.Next = 0
				m[7] = p
			case "order":
				m[3].Keys[1] = "z"
			case "separator":
				m[7].Keys[1] = "b"
			case "duplicate":
				m[8].Keys[1] = "a"
			case "alias":
				m[7].Children[1] = 1
			case "unreachable":
				p := m[7]
				p.Keys = p.Keys[:1]
				p.Children = p.Children[:1]
				m[7] = p
			case "root":
				x.Root = 1
			case "zero":
				m[7].Children[0] = 0
			case "shape":
				p := m[3]
				p.Values = nil
				m[3] = p
			case "levels":
				p := m[7]
				p.Level = 1
				m[7] = p
			case "leaf":
				m[7].Children[0] = 2
			case "parent":
				p := m[8]
				p.Next = 4
				m[8] = p
			}
			if e := x.Walk(t.Context(), func(uint64, []string, []int) error { t.Fatal("premature emission"); return nil }); e == nil {
				t.Fatal(field)
			}
		})
	}
	tree.Root, tree.First, tree.Last, tree.Levels, tree.Records = 0, 0, 0, 0, 0
	if e := tree.Walk(t.Context(), emit); e != nil {
		t.Fatal(e)
	}
}

func FuzzLinked(fz *testing.F) {
	fz.Add([]byte{})
	fz.Add([]byte{3, 1, 4})
	fz.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64 {
			return
		}
		tree, m := linkedDemo()
		for i := 0; i+2 < len(data); i += 3 {
			id := uint64(data[i] % 9)
			p := m[id]
			v := uint64(data[i+2])
			switch data[i+1] % 6 {
			case 0:
				p.Previous = v
			case 1:
				p.Next = v
			case 2:
				p.Level = int(v)
			case 3:
				if len(p.Children) != 0 {
					p.Children[0] = v
				}
			case 4:
				if len(p.Keys) != 0 {
					p.Keys[0] = string(data[i+2 : i+3])
				}
			case 5:
				tree.Root = v
			}
			m[id] = p
		}
		var calls int
		err := tree.Walk(t.Context(), func(id uint64, k []string, v []int) error {
			if len(k) != len(v) {
				t.Fatal(id)
			}
			calls += len(v)
			return nil
		})
		if err != nil && calls != 0 || err == nil && calls != 6 {
			t.Fatal(err, calls)
		}
	})
}
