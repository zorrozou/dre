package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"testing"
)

func TestDiscoveryContext(t *testing.T) {
	w := c.Span{Offset: 3, Length: 4097}
	starts := c.Span{Offset: 515, Length: 512}
	for _, name := range []string{"zip", "lucene", "tar", "pdf", "mp4", "text", "translog-hint"} {
		ds, e := driver.Select([]string{"gzip", name})
		if e != nil || discovery(starts, w, ds) != w {
			t.Fatal(name, e)
		}
	}
	d := []driver.Driver{{Name: "demo", Offset: 256}}
	if s := discovery(starts, w, d); s.Offset != starts.Offset || s.Length != 768 {
		t.Fatal(s)
	}
	d[0].Offset = 16 << 20
	if s := discovery(starts, w, d); s.Offset != starts.Offset || s.End() != w.End() {
		t.Fatal(s)
	}
}
