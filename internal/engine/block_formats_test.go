package engine

import (
	"math"
	"slices"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

// A table or label may never claim evidence excluded by the plan.
func TestBlockFormatEvidenceCounts(t *testing.T) {
	names := []string{"gzip", "lucene", "zip"}
	base := c.BlockEvidence{
		CheckedRoots: 3, Hits: 2,
		Formats: []c.BlockFormatEvidence{
			{Format: "gzip", CheckedRoots: 2, Hits: 1},
			{Format: "lucene"},
			{Format: "zip", CheckedRoots: 1, Hits: 1},
		},
		Examples: []c.BlockExample{{Format: "gzip"}, {Format: "zip"}, {Format: "gzip"}},
	}
	if !validFormatCounts(names, base) || !validFormatCounts(nil, c.BlockEvidence{Examples: []c.BlockExample{{}}}) {
		t.Fatal(base)
	}
	if validFormatCounts(nil, base) || validFormatCounts(nil, c.BlockEvidence{Examples: base.Examples}) {
		t.Fatal("undeclared format")
	}
	for i, change := range []func(*c.BlockEvidence){
		func(v *c.BlockEvidence) { v.Formats = v.Formats[:2] },
		func(v *c.BlockEvidence) { v.Formats[0].Format = "zip" },
		func(v *c.BlockEvidence) { v.Formats[2].Format = "rar" },
		func(v *c.BlockEvidence) { v.Formats[2].Hits = math.MaxInt },
		func(v *c.BlockEvidence) { v.Formats[1].Hits = -1 },
		func(v *c.BlockEvidence) { v.Formats[1].CheckedRoots = -1 },
		func(v *c.BlockEvidence) { v.Formats[0].CheckedRoots = math.MaxInt },
		func(v *c.BlockEvidence) { v.Formats[1].CheckedRoots = 1; v.CheckedRoots++ },
		func(v *c.BlockEvidence) { v.Formats[1].Hits = 1; v.Hits++ },
		func(v *c.BlockEvidence) { v.Hits++ },
		func(v *c.BlockEvidence) { v.CheckedRoots++ },
		func(v *c.BlockEvidence) { v.Examples[0].Format = "zip" },
		func(v *c.BlockEvidence) { v.Examples[1].Format = "lucene" },
		func(v *c.BlockEvidence) { v.Examples[1].Format = "" },
		func(v *c.BlockEvidence) { v.Examples[1].Format = "unexpected" },
	} {
		v := base
		v.Formats = slices.Clone(base.Formats)
		v.Examples = slices.Clone(base.Examples)
		change(&v)
		if validFormatCounts(names, v) {
			t.Fatal(i, v)
		}
	}
}

func FuzzBlockFormatCounts(f *testing.F) {
	f.Add([]byte{2, 1, 0, 0, 1, 1, 3, 2, 0, 2, 0})
	f.Add([]byte{1, 2, 0, 0, 2, 3, 3, 5, 0, 2, 2})
	f.Add([]byte{1, 1, 0, 0, 1, 1, 2, 2, 0, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 8 || len(b) > 16 {
			return
		}
		names := []string{"gzip", "lucene", "zip"}
		row := c.BlockEvidence{CheckedRoots: int(b[6]), Hits: int(b[7])}
		total, matches := 0, 0
		left := map[string]int{}
		want := true
		for i, name := range names {
			r, n := int(int8(b[2*i])), int(int8(b[2*i+1]))
			if r < 0 || n < 0 || (r > 0) != (n > 0) {
				want = false
			}
			left[name] = r
			total += r
			matches += n
			row.Formats = append(row.Formats, c.BlockFormatEvidence{Format: name, CheckedRoots: r, Hits: n})
		}
		if total != row.CheckedRoots || matches != row.Hits {
			want = false
		}
		for _, k := range b[8:] {
			name := "unexpected"
			if k < 3 {
				name = names[k]
			}
			left[name]--
			if left[name] < 0 {
				want = false
			}
			row.Examples = append(row.Examples, c.BlockExample{Format: name})
		}
		if validFormatCounts(names, row) != want {
			t.Fatal(row, want)
		}
	})
}
