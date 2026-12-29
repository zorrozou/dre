package carve_test

import (
	"testing"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
)

func TestMatchDiscoveryGaps(t *testing.T) {
	span := func(off, n int64) c.Span { return c.Span{Offset: off, Length: n} }
	full, part := span(50, 100), span(70, 40)
	gaps := []c.Span{span(50, 8), span(68, 5), span(77, 3), span(104, 10), span(137, 6)}
	want := []c.Span{span(70, 3), span(77, 3), span(104, 6)}
	markers := carve.Markers{Gaps: want}
	if !markers.MatchGaps(gaps, full, part) || !(carve.Markers{}).MatchGaps(gaps, full, span(80, 24)) {
		t.Fatal("incorrect clipping")
	}
	for _, bad := range [][]c.Span{nil, gaps, want[:2], want[1:], {span(69, 4), want[1], want[2]}, {want[0], want[1], span(104, 7)}} {
		if (carve.Markers{Gaps: bad}).MatchGaps(gaps, full, part) {
			t.Fatalf("accepted changed evidence: %v", bad)
		}
	}
	for _, bad := range []c.Span{span(-1, 2), span(49, 1), span(145, 6), span(143, 1), span(142, 1), span(141, 0)} {
		if markers.MatchGaps(append(gaps, bad), full, part) {
			t.Fatalf("unbounded or noncanonical gap: %v", bad)
		}
	}
	if markers.MatchGaps(gaps, full, span(48, 62)) || markers.MatchGaps(gaps, full, span(70, 0)) {
		t.Fatal("bad window")
	}
}
