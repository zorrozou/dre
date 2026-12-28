package source

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Force an actual short read through the shared File implementation on
// a disposable ordinary image. No live block mapping is ever truncated.
func TestShortReadPreservesEvidence(t *testing.T) {
	p := t.TempDir() + "/fixture"
	if e := os.WriteFile(p, bytes.Repeat([]byte{77}, 4096), 0600); e != nil {
		t.Fatal(e)
	}
	o, e := Metadata(p)
	if e != nil {
		t.Fatal(e)
	}
	h, e := Open(o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	if e = os.Truncate(p, 517); e != nil {
		t.Fatal(e)
	}
	buf := bytes.Repeat([]byte{0xa5}, 27)
	n, e := h.ReadAt(buf, 500)
	if n != 17 || !errors.Is(e, io.EOF) || !bytes.Equal(buf[:17], bytes.Repeat([]byte{77}, 17)) || !bytes.Equal(buf[17:], bytes.Repeat([]byte{0xa5}, 10)) {
		t.Fatal("short read hidden", n, e)
	}
	if !errors.Is(h.Check(), c.ErrIdentity) {
		t.Fatal("truncation unnoticed")
	}
}
