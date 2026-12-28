package source

import (
	"errors"
	"os"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestPlacementGuard(t *testing.T) {
	p := t.TempDir()
	work, out := p+"/workspace", p+"/output"
	for _, v := range []string{work, out} {
		if e := os.Mkdir(v, 0700); e != nil {
			t.Fatal(e)
		}
	}
	_, w, e := Directory(work)
	if e != nil {
		t.Fatal(e)
	}
	_, u, e := Directory(out)
	if e != nil {
		t.Fatal(e)
	}
	s := &Set{files: map[string]*File{}}
	if e := s.BindPlacement(c.PlanSpec{Placement: "extra"}); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
	s.files["raw"] = &File{id: c.Origin{Block: c.BlockIdentity{Number: "7:0"}}}
	s.order = []string{"raw"}
	if e = s.BindPlacement(c.PlanSpec{}); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
	// Replace one directory at a time. The same name and permissions
	// must not authorize a fresh destination. No device access is needed.
	s.files = nil
	s.order = nil
	s.placement = &placement{work: work, workID: w, output: out, outputID: u}
	if e := s.checkPlacement(); e != nil {
		t.Fatal(e)
	}
	for _, dir := range []string{out, work} {
		if e := os.Rename(dir, dir+".before"); e != nil {
			t.Fatal(e)
		}
		if e := os.Mkdir(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if !errors.Is(s.checkPlacement(), c.ErrIdentity) {
			t.Fatal("replacement accepted")
		}
		if e := os.Remove(dir); e != nil {
			t.Fatal(e)
		}
		if e := os.Rename(dir+".before", dir); e != nil {
			t.Fatal(e)
		}
	}
}
