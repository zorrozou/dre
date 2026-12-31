package dre

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestCoverageGapPages(t *testing.T) {
	d := &DirectoryReport{}
	// Equal counts test the object-ID string tie breaker. No integer
	// conversion or page insertion order should change pagination.
	for i := 257; i > 0; i-- {
		d.Pages = append(d.Pages, DirectoryPage{Owner: "id" + strconv.Itoa(1000+i), Parent: "missing" + strconv.Itoa(1000+i), State: "released"})
		d.Entries = append(d.Entries, entryExample(len(d.Pages)-1, "77", "file", "test"))
	}
	r := Report{Directories: d}
	ctx := t.Context()
	for _, size := range []int{1, 7, 32} {
		for offset := 0; offset <= 257; offset += size {
			x, err := summarizeDirectoryCoverage(ctx, r, "s", DirectoryCoverageQuery{Limit: size, Offset: offset})
			if err != nil || len(x.Gaps) != min(size, 257-offset) || x.GapGroups != 257 || x.Names != 257 || x.Observations != 257 {
				t.Fatal(size, offset, x, err)
			}
			for i, g := range x.Gaps {
				if g.Object != "missing"+strconv.Itoa(1001+i+offset) || g.ExampleRef != 256-i-offset || g.Reason != "missing-owner" {
					t.Fatal(size, offset, i, g)
				}
			}
		}
	}
	maxInt := int(^uint(0) >> 1)
	for _, n := range []int{257, 258, maxInt - 1, maxInt} {
		x, e := summarizeDirectoryCoverage(ctx, r, "s", DirectoryCoverageQuery{Limit: 32, Offset: n})
		if e != nil || len(x.Gaps) != 0 || x.GapGroups != 257 {
			t.Fatal(x, e)
		}
	}
	for _, q := range []DirectoryCoverageQuery{{Offset: 1}, {Offset: 1, Limit: 32}, {Offset: -1, Limit: 3}, {Offset: 0, Limit: 33}} {
		if x, err := QueryDirectoryCoverage(ctx, "", strings.Repeat("a", 64), "", q); !errors.Is(err, ErrRange) || !reflect.DeepEqual(x, DirectoryCoverage{}) {
			t.Fatal(q, x, err)
		}
	}
}
