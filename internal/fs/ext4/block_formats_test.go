package ext4

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A change in format or geometry must not replenish the cumulative
// expansion allowance. Keep this test small by supplying a tiny budget.
func TestBlockFormatSharedExpansion(t *testing.T) {
	var g, z bytes.Buffer
	raw := bytes.Repeat([]byte("abcdefgh"), 20)
	gz := gzip.NewWriter(&g)
	if _, e := gz.Write(raw); e != nil {
		t.Fatal(e)
	}
	if e := gz.Close(); e != nil {
		t.Fatal(e)
	}
	zw := zip.NewWriter(&z)
	entry, e := zw.Create("test")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = entry.Write(raw); e != nil {
		t.Fatal(e)
	}
	if e = zw.Close(); e != nil {
		t.Fatal(e)
	}
	try := func(kind priorFormat, b int64, budget archiveAllowance) (archiveAllowance, bool, error) {
		t.Helper()
		data := make([]byte, b)
		if kind == priorGZIP {
			copy(data, g.Bytes())
		} else {
			copy(data, z.Bytes())
		}
		view, e := content.NewSource(bytes.NewReader(data), "object", c.ViewDescriptor{ID: "object", Read: c.Span{Length: b}}, nil, 17, 0)
		if e != nil {
			t.Fatal(e)
		}
		m := rawMapping{pages: []*rawNode{{id: 1}}, extents: []leafExtent{{physical: 2, count: 1}}}
		runs, e := m.runs(b, "source", b)
		if e != nil {
			t.Fatal(e)
		}
		s := rawSearch{member: f.Member{ID: "source"}, format: kind, archiveBudget: budget, layout: &rawLayout{block: b}, keys: 4096,
			options: f.PriorOptions{MaxRecord: b, MaxExpanded: int64(len(raw)), MaxCandidates: 2}, byMapping: map[[32]byte]int{}}
		ok, e := s.archivePrefix(t.Context(), m, view, runs)
		if ok != (len(s.objects) == 1) {
			t.Fatal(ok, len(s.objects), e)
		}
		return s.archiveBudget, ok, e
	}
	for _, order := range [][2]priorFormat{{priorGZIP, priorZIP}, {priorZIP, priorGZIP}} {
		for _, exact := range []bool{true, false} {
			budget := newArchiveAllowance()
			budget.Expanded = int64(len(raw) * 2)
			if !exact {
				budget.Expanded--
			}
			after, ok, e := try(order[0], 1024, budget)
			if !ok || e != nil || after.Expanded != budget.Expanded-int64(len(raw)) {
				t.Fatal(order, after, ok, e)
			}
			final, ok, e := try(order[1], 4096, after)
			if ok != exact || exact && (e != nil || final.Expanded != 0) || !exact && !errors.Is(e, c.ErrBudget) {
				t.Fatal(order, exact, final, ok, e)
			}
		}
	}
}
