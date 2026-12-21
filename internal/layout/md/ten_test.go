package md

import (
	"math"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func tenArray(width int, layout uint32, size int64) c.MDArray {
	return c.MDArray{Level: 10, Members: make([]string, width), Layout: layout, Component: size, Chunk: 4096}
}

func TestTenHandMap(t *testing.T) {
	const unit = 4096
	// Physical row, then member slot. The order of replicas is diagnostic.
	for _, tc := range []struct {
		width  int
		layout uint32
		chunks int64
		index  int64
		want   [][2]int
	}{
		{3, 0x102, 6, 1, [][2]int{{0, 2}, {1, 0}}},
		{3, 0x102, 6, 2, [][2]int{{1, 1}, {1, 2}}},
		{4, 0x201, 8, 3, [][2]int{{0, 3}, {4, 0}}},
		{4, 0x10201, 8, 5, [][2]int{{2, 1}, {3, 2}}},
		{5, 0x40201, 9, 4, [][2]int{{0, 4}, {4, 2}}},
		{6, 0x202, 8, 2, [][2]int{{0, 4}, {4, 0}, {0, 5}, {4, 1}}},
		{6, 0x10202, 8, 3, [][2]int{{2, 0}, {3, 2}, {2, 1}, {3, 3}}},
	} {
		g, _, err := newTen(tenArray(tc.width, tc.layout, tc.chunks*unit))
		if err != nil {
			t.Fatal(tc, err)
		}
		got, e := g.locations(tc.index)
		if e != nil || len(got) != len(tc.want) {
			t.Fatal(tc, got, e)
		}
		for i, pair := range tc.want {
			if got[i].slot != pair[1] || got[i].pos != int64(pair[0]*unit) {
				t.Fatal(tc, got)
			}
		}
	}
}

func TestTenExhaustiveSmall(t *testing.T) {
	for width := 2; width <= 12; width++ {
		for near := 1; near <= width; near++ {
			for far := 1; near*far <= width; far++ {
				if near*far < 2 {
					continue
				}
				for _, flags := range []int{0, 1 << 16, 2 << 17, 2<<17 | 1<<16} {
					for _, rows := range []int64{3, 7, 12, 17} {
						m := tenArray(width, uint32(flags|near|far<<8), rows*4096+512)
						g, size, e := newTen(m)
						if rows < int64(far) || flags != 0 && far > 1 && width%near != 0 {
							if e == nil {
								t.Fatal("accepted unsupported layout", m)
							}
							continue
						}
						expected := rows / int64(far) * int64(width) / int64(near)
						if e != nil || size != expected*4096 {
							t.Fatal(m, size, expected, e)
						}
						used := map[[2]int64]bool{}
						for i := int64(0); i < expected; i++ {
							rr, e := g.locations(i)
							if e != nil || len(rr) != near*far {
								t.Fatal(g, i, rr, e)
							}
							seen := map[int]bool{}
							for _, r := range rr {
								key := [2]int64{int64(r.slot), r.pos}
								if seen[r.slot] || used[key] || r.pos < 0 || r.pos%4096 != 0 || r.pos >= rows*4096 || r.slot < 0 || r.slot >= width {
									t.Fatal("overlap or range", g, i, rr, key)
								}
								used[key] = true
								seen[r.slot] = true
							}
						}
						if _, e := g.locations(expected); e == nil {
							t.Fatal("out of range", g)
						}
					}
				}
			}
		}
	}
}

func TestTenInvalid(t *testing.T) {
	for _, layout := range []uint32{0, 2, 0x100, 0x101, 0x105, 0x20201, 0x60201, 0x80102} {
		if _, _, e := newTen(tenArray(4, layout, 8192)); e == nil {
			t.Fatal(layout)
		}
	}
	for _, chunk := range []int64{0, -1, 2048, 6144, 128 << 20} {
		m := tenArray(4, 0x102, 1<<30)
		m.Chunk = chunk
		if _, _, e := newTen(m); e == nil {
			t.Fatal(chunk)
		}
	}
	if _, _, e := newTen(tenArray(4, 0x102, math.MaxInt64)); e == nil {
		t.Fatal("overflow")
	}
}
