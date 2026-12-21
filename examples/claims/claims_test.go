package claims_test

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"testing"
)

func TestAllocationEvidence(t *testing.T) {
	slots := []f.Slot{{ID: "data", Size: 8192}, {ID: "wal", Size: 8192}}
	block := f.Span{Offset: 4096, Length: 4096}
	claims := []u.Claim{
		{Member: "data", Span: block, Share: "validated-ref-15"},
		{Member: "data", Span: block, Share: "validated-ref-15"},
		{Member: "wal", Span: block},
		{Member: "data", Span: f.Span{Length: 4096}},
	}
	if got, e := u.FindOverlaps(t.Context(), slots, claims); e != nil || len(got) != 0 {
		t.Fatal(e, got)
	}
	// A metadata pointer inside the shared block invalidates both versions.
	claims = append(claims, u.Claim{Member: "data", Span: f.Span{Offset: 4800, Length: 80}})
	got, e := u.FindOverlaps(t.Context(), slots, claims)
	if e != nil || len(got) != 3 || got[0].Index != 0 || got[1].Index != 1 || got[2].Index != 4 {
		t.Fatal(e, got)
	}
	for _, x := range got {
		if x.Offset != 4800 || x.Length != 80 {
			t.Fatal(x)
		}
	}
}
