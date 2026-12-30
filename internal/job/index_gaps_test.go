package job

import (
	"math"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func gapPlan(flat, carving bool) c.PlanSpec {
	p := c.PlanSpec{Algorithm: c.Algorithm}
	q := &p.Request
	q.Drivers = []string{"ext4"}
	p.Filesystems = []c.DriverSpec{{Name: "ext4"}}
	if carving {
		q.Drivers = append(q.Drivers, "lucene")
	}
	q.Read = c.Span{Offset: 3, Length: 1033}
	if flat {
		q.Source = "input"
	} else {
		q.Storage = &c.Storage{Target: "a", Members: []c.MemberSpec{
			{ID: "a", Path: "one", Read: c.Span{Offset: 101, Length: 4096}},
			{ID: "b", Path: "two", Read: c.Span{Offset: 101, Length: 4096}},
			{ID: "c", MissingBytes: 4096},
		}}
	}
	return p
}

func TestIndexDeclaredGaps(t *testing.T) {
	gaps := []c.Span{{Offset: 113, Length: 1}, {Offset: 117, Length: 3}}
	for _, carve := range []bool{false, true} {
		for _, flat := range []bool{false, true} {
			earlier := gapPlan(flat, carve)
			baseline := indexSelection(earlier)
			if !baseline.eligible() || baseline.conflicts(baseline) {
				t.Fatal("baseline")
			}
			changed := gapPlan(flat, carve)
			changed.Request.Gaps = gaps
			other := indexSelection(changed)
			if !baseline.conflicts(other) || !other.conflicts(baseline) || other.conflicts(other) {
				t.Fatal("logical change")
			}
			shifted := gapPlan(flat, carve)
			shifted.Request.Read.Offset++
			if other.conflicts(indexSelection(shifted)) || other.conflicts(indexSelection(gapPlan(flat, !carve))) {
				t.Fatal("unlike views")
			}
			broken := gapPlan(flat, carve)
			for i, spans := range [][]c.Span{
				{{Offset: 2, Length: 2}}, {{Offset: 113, Length: 0}}, {{Offset: math.MaxInt64, Length: 1}},
				{gaps[1], gaps[0]}, {gaps[1], gaps[1]}, {{Offset: 116, Length: 1}, gaps[1]},
				{{Offset: 1035, Length: 2}},
			} {
				broken.Request.Gaps = spans
				if indexSelection(broken).gaps.read.Valid() || baseline.conflicts(indexSelection(broken)) {
					t.Fatal("unverified gaps", i)
				}
			}
		}
		earlier := gapPlan(false, carve)
		earlier.Request.Storage.Members[0].Gaps = gaps
		a := indexSelection(earlier)
		b := gapPlan(false, carve)
		b.Request.Storage.Members[1].Gaps = gaps
		if !a.conflicts(indexSelection(b)) || !indexSelection(b).conflicts(a) {
			t.Fatal("different members")
		}
		for i, alter := range []func(*c.Request){
			func(q *c.Request) { q.Storage.Members[1].ID = "a" },
			func(q *c.Request) { q.Storage.Members[2].Path = "missing" },
			func(q *c.Request) { q.Storage.Members[2].Gaps = gaps },
			func(q *c.Request) { q.Storage.Members[1].Device = true },
			func(q *c.Request) { q.Storage.Members[1].Read.Offset++ },
			func(q *c.Request) { q.Storage.Members[1].Gaps = []c.Span{{Offset: 3, Length: 1}} },
			func(q *c.Request) { q.Storage.Members[1].Gaps = make([]c.Span, 4097) },
			func(q *c.Request) { q.Storage.Members = q.Storage.Members[:1] },
			func(q *c.Request) { q.Device = true },
		} {
			x := gapPlan(false, carve)
			alter(&x.Request)
			if a.conflicts(indexSelection(x)) || indexSelection(x).conflicts(a) {
				t.Fatal("unlike or invalid members", i)
			}
		}
	}
}

func FuzzDeclaredGapConflict(fz *testing.F) {
	fz.Add(int64(0), int64(1), int64(2), int64(1))
	fz.Add(int64(0), int64(1), int64(1), int64(2))
	fz.Add(int64(math.MaxInt64), int64(1), int64(200), int64(9))
	fz.Fuzz(func(t *testing.T, x, n, y, m int64) {
		p := gapPlan(true, false)
		p.Request.Read = c.Span{Length: 1024}
		a := indexSelection(p)
		p.Request.Gaps = []c.Span{{Offset: x, Length: n}, {Offset: y, Length: m}}
		b := indexSelection(p)
		want := x >= 0 && n > 0 && n <= 1024 && x <= 1024-n && y > x+n && m > 0 && m <= 1024 && y <= 1024-m
		if a.conflicts(b) != want || b.conflicts(a) != want || b.conflicts(b) {
			t.Fatal(x, n, y, m, want)
		}
	})
}
