package source

import (
	"os"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestSameStorage(t *testing.T) {
	p := t.TempDir() + "/fixture"
	if e := os.WriteFile(p, []byte("synthetic"), 0600); e != nil {
		t.Fatal(e)
	}
	f, e := os.Stat(p)
	if e != nil {
		t.Fatal(e)
	}
	a := location{disk: "7:7", file: f, span: c.Span{Offset: 4096, Length: 8192}}
	for i, z := range []struct {
		x    location
		want bool
	}{
		{a, true},
		{location{disk: "7:7", span: c.Span{Offset: 12288, Length: 1}}, false},
		{location{disk: "7:7", span: c.Span{Offset: 12287, Length: 1}}, true},
		{location{disk: "7:8", span: a.span}, false},
		{location{disk: "7:8", file: f, span: a.span}, true},
		{location{file: f, span: c.Span{Length: 16384}}, true},
		{location{file: f, span: c.Span{Length: 4096}}, false},
		{location{file: f, span: c.Span{Length: 4097}}, true},
	} {
		if a.overlaps(z.x) != z.want || z.x.overlaps(a) != z.want {
			t.Fatal(i)
		}
	}
}
