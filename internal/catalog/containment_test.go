package catalog

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"math/rand"
	"testing"
)

func TestContainment(t *testing.T) {
	hit := func(name, view string, a, n int64) c.Candidate {
		return c.Candidate{ID: name, Grade: "verified", ViewID: view, Readable: n, Disposition: "complete", Region: c.Span{Offset: a, Length: n}}
	}
	list := []c.Candidate{hit("a", "v", 0, 100), hit("b", "v", 80, 100), hit("c", "v", 90, 5), hit("d", "v", 100, 8), hit("e", "v", 181, 5), hit("f", "v", 0, 100), hit("g", "other", 5, 5), hit("h", "v", 0, 4), hit("i", "v", 0, 1000)}
	list[8].Grade = "invalid"
	rand := rand.New(rand.NewSource(39))
	for i := 0; i < 12; i++ {
		rand.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		r := c.Report{Candidates: list}
		if e := Containment(&r, true); e != nil {
			t.Fatal(e)
		}
		if r.Summary.Nested != 3 || r.Summary.Outer != 5 || r.Summary.SuppressedBytes != 17 {
			t.Fatal(r.Summary)
		}
		for _, x := range r.Candidates {
			want := map[string]string{"c": "b", "d": "b", "h": "a"}[x.ID]
			if x.ContainedBy != want || x.NestedReportOnly != (want != "") {
				t.Fatal(x)
			}
		}
		if e := Containment(&r, false); e != nil || r.Summary.SuppressedBytes != 0 {
			t.Fatal(r)
		}
	}
}
func TestIncompleteParentDoesNotSuppress(t *testing.T) {
	for _, d := range []string{"withheld", "fragments", ""} {
		outer := c.Candidate{ID: "o", ViewID: "view", Region: c.Span{Length: 30}, Grade: "verified", Readable: 30, Disposition: d}
		child := c.Candidate{ID: "i", ViewID: "view", Region: c.Span{Offset: 1, Length: 10}, Grade: "verified", Readable: 10, Disposition: "complete"}
		r := c.Report{Candidates: []c.Candidate{outer, child}}
		if e := Containment(&r, true); e != nil || r.Candidates[1].NestedReportOnly || r.Summary.SuppressedBytes != 0 {
			t.Fatal(r)
		}
	}
}
