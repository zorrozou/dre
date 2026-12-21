package btree_test

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"testing"

	b "github.com/zorrozou/dre/pkg/btree"
)

type page = b.Page[uint64, int, int]
type leaf = b.Leaf[uint64, int, int]
type tree = b.Tree[uint64, int, int]

var domain = b.Range[uint64]{End: 100}

func fixture() (tree, map[int]page, *[]int) {
	nodes := map[int]page{
		0: {Keys: []uint64{2, 30, 70}, Children: []int{1, 2, 3}},
		1: {Keys: []uint64{4, 9}, Values: []int{40, 90}},
		2: {Keys: []uint64{30, 33}, Values: []int{300, 330}},
		3: {Keys: []uint64{90, 99}, Values: []int{900, 990}},
	}
	var reads []int
	t := tree{Root: 0, Compare: cmp.Compare[uint64], ID: func(n int) uint64 { return uint64(n) }, Limits: b.Limits{Depth: 2, Pages: 4, Keys: 9}, Read: func(ctx context.Context, n int) (page, error) {
		reads = append(reads, n)
		p, ok := nodes[n]
		if !ok {
			return page{}, b.ErrUnavailable
		}
		return p, nil
	}}
	return t, nodes, &reads
}
func collect(t tree) ([]leaf, error) {
	var out []leaf
	e := t.Walk(context.Background(), domain, func(x leaf) error { out = append(out, x); return nil })
	return out, e
}
func TestPointAndGap(t *testing.T) {
	s, m, reads := fixture()
	for i := uint64(0); i < 100; i++ {
		*reads = nil
		v, ok, e := s.Lookup(context.Background(), domain, i)
		expect := i == 4 || i == 9 || i == 30 || i == 33 || i == 90 || i == 99
		if e != nil || ok != expect || ok && v != int(i)*10 || len(*reads) > 2 {
			t.Fatal(i, v, ok, e, *reads)
		}
	}
	if _, _, err := s.Lookup(context.Background(), domain, 100); err != b.ErrInvalid {
		t.Fatal(err)
	}
	delete(m, 2)
	if _, err := collect(s); err != b.ErrUnavailable {
		t.Fatal(err)
	}
	s.AllowGaps = true
	leaves, e := collect(s)
	if e != nil || len(leaves) != 3 {
		t.Fatal(e, leaves)
	}
	for i, x := range leaves {
		bounds := []uint64{0, 30, 70, 100}
		if x.Start != bounds[i] || x.End != bounds[i+1] || x.Ref != i+1 || x.Unbounded || errors.Is(x.Gap, b.ErrUnavailable) != (i == 1) {
			t.Fatal(x)
		}
	}
	if _, ok, e := s.Lookup(context.Background(), domain, 39); ok || !errors.Is(e, b.ErrUnavailable) {
		t.Fatal(ok, e)
	}
	*reads = nil
	if v, ok, e := s.Lookup(context.Background(), domain, 90); !ok || v != 900 || e != nil || !slices.Equal(*reads, []int{0, 3}) {
		t.Fatal(v, ok, e, *reads)
	}
	delete(m, 0)
	if out, e := collect(s); len(out) != 0 || e != b.ErrUnavailable {
		t.Fatal(out, e)
	}
}
func TestReject(t *testing.T) {
	for _, mutate := range []func(map[int]page){
		func(m map[int]page) { m[0].Keys[2] = 30 },
		func(m map[int]page) { m[0].Keys[1] = 71 },
		func(m map[int]page) { m[2].Keys[0] = 29 },
		func(m map[int]page) { m[1].Keys[0] = 1 },
		func(m map[int]page) { m[1].Keys[1] = 30 },
		func(m map[int]page) { m[3].Keys[1] = 100 },
		func(m map[int]page) { m[3].Keys[0] = 99 },
		func(m map[int]page) { m[2] = page{} },
		func(m map[int]page) { m[2] = page{Keys: []uint64{30}} },
		func(m map[int]page) { m[0].Children[1] = 1 },
		func(m map[int]page) { m[0].Children[0] = 0 },
		func(m map[int]page) { m[1] = page{Keys: []uint64{3}, Children: []int{3}} },
		func(m map[int]page) { m[1] = page{Keys: []uint64{3}, Children: []int{1}, Values: []int{8}} },
		func(m map[int]page) {
			m[1] = page{Keys: []uint64{3}, Children: []int{4}}
			m[4] = page{Keys: []uint64{3}, Values: []int{6}}
		},
	} {
		s, m, _ := fixture()
		mutate(m)
		s.AllowGaps = true
		s.Limits = b.Limits{Depth: 4, Pages: 8, Keys: 20}
		if a, e := collect(s); !errors.Is(e, b.ErrInvalid) {
			t.Fatal(m, a, e)
		}
	}
}
func TestBudgets(t *testing.T) {
	for _, limits := range []b.Limits{{}, {Depth: 65, Pages: 4, Keys: 9}, {Depth: 1, Pages: 4, Keys: 9}, {Depth: 2, Pages: 3, Keys: 9}, {Depth: 2, Pages: 4, Keys: 8}} {
		s, _, _ := fixture()
		s.Limits = limits
		s.AllowGaps = true
		if _, e := collect(s); !errors.Is(e, b.ErrLimit) {
			t.Fatal(limits, e)
		}
	}
	s, _, reads := fixture()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, e := s.Lookup(ctx, domain, 30); e != context.Canceled || len(*reads) != 0 {
		t.Fatal(*reads, e)
	}
	stop := errors.New("stop")
	if e := s.Walk(context.Background(), domain, func(leaf) error { return stop }); e != stop || len(*reads) != 2 {
		t.Fatal(*reads, e)
	}
	s.AllowGaps = true
	s.Read = func(_ context.Context, _ int) (page, error) { return page{}, stop }
	if _, e := collect(s); e != stop {
		t.Fatal(e)
	}
}
func TestOpenEnd(t *testing.T) {
	s, m, _ := fixture()
	m[0] = page{}
	if l, err := collect(s); err != nil || len(l) != 1 || len(l[0].Keys) != 0 {
		t.Fatal(l, err)
	}
	m[0] = page{Keys: []uint64{math.MaxUint64}, Values: []int{42}}
	v, ok, e := s.Lookup(context.Background(), b.Range[uint64]{Unbounded: true}, math.MaxUint64)
	if e != nil || !ok || v != 42 {
		t.Fatal(v, ok, e)
	}
}
func FuzzWalk(f *testing.F) {
	f.Add([]byte{10, 8, 1, 4, 3, 2, 7, 0})
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 || len(data) > 128 {
			return
		}
		s, m, _ := fixture()
		s.AllowGaps = true
		s.Limits = b.Limits{Depth: 7, Pages: 24, Keys: 64}
		for j := 0; j+3 < len(data); j += 4 {
			id := int(data[j] % 20)
			p := page{Keys: []uint64{uint64(data[j+1]), uint64(data[j+2])}}
			if data[j+3]%2 == 0 {
				p.Children = []int{int(data[j+1] % 20), int(data[j+3] % 20)}
			} else {
				p.Values = []int{1, 2}
			}
			m[id] = p
		}
		out, err := collect(s)
		if err != nil {
			return
		}
		var pos uint64
		for _, x := range out {
			if pos != x.Start || pos >= x.End || x.End > 100 || x.Unbounded {
				t.Fatal(out)
			}
			pos = x.End
			for i, k := range x.Keys {
				if k < x.Start || k >= x.End || i > 0 && x.Keys[i-1] >= k {
					t.Fatal(x)
				}
				v, ok, e := s.Lookup(context.Background(), domain, k)
				if e != nil || !ok || v != x.Values[i] {
					t.Fatal(x, v, ok, e)
				}
			}
		}
		if pos != 100 {
			t.Fatal(pos)
		}
	})
}
