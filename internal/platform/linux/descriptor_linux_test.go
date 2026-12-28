//go:build linux && (amd64 || arm64)

package linux

import (
	"errors"
	"os"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestDescriptorFields(t *testing.T) {
	o := c.Origin{Size: 32768, Block: c.BlockIdentity{ReadOnly: true, Logical: 512, Physical: 4096, Sequence: 303}}
	x := readings{1, 512, 4096, 32768, 303}
	if x.check(o) != nil {
		t.Fatal("match")
	}
	for i, f := range []func(*readings){
		func(r *readings) { r.ro = 0 },
		func(r *readings) { r.logical = 4096 },
		func(r *readings) { r.physical = 512 },
		func(r *readings) { r.length-- },
		func(r *readings) { r.sequence++ },
		func(r *readings) { r.sequence = 0 },
	} {
		r := x
		f(&r)
		if !errors.Is(r.check(o), c.ErrIdentity) {
			t.Fatal(i)
		}
	}
	f, e := os.CreateTemp(t.TempDir(), "ordinary")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if !errors.Is(CheckDescriptor(f, o), c.ErrIdentity) {
		t.Fatal("ordinary fd passed block check")
	}
}

func TestUnpinnedObjects(t *testing.T) {
	p := t.TempDir() + "/ordinary"
	if e := os.WriteFile(p, []byte("example"), 0600); e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(p)
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{"/", p, "relative", p + "/../ordinary"} {
		if h, e := pin(q, st); e == nil {
			h.Close()
			t.Fatal("pinned ordinary file")
		}
	}
}
