// This example is also built in a module outside the repository.
package rawindex_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	"github.com/zorrozou/dre/pkg/rawindex"
)

func TestLocateBlock(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q := dre.Request{Source: filepath.Join(base, "disk"), Work: filepath.Join(base, "work"), Output: filepath.Join(base, "out"), RawBlockSize: 512}
	for _, dir := range []string{q.Output, q.Work} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	source := append(make([]byte, 512), []byte("tail-data")...)
	if err := os.WriteFile(q.Source, source, 0400); err != nil {
		t.Fatal(err)
	}
	p, err := dre.Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	// A caller controls authorization. This test fixture is newly created.
	r, err := dre.Run(t.Context(), p, dre.Grant{PlanID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(q.Output, "job-"+p.ID)
	open := func(name string) *os.File {
		f, e := os.Open(filepath.Join(folder, name))
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	packed := open("RAW_FRAGMENTS.bin")
	files := rawindex.Files{Data: packed, Index: open("RAW_FRAGMENTS.idx"), Map: open("RAW_FRAGMENTS.map")}
	found, err := rawindex.Inspect(t.Context(), *r.RawFragments, files, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if found[0].Segments[0].State != rawindex.Zero {
		t.Fatal("zero block missing")
	}
	x := found[1].Segments[0]
	if x.State != rawindex.Data || x.Source != 512 || x.Offset != 0 || x.Length != 9 {
		t.Fatal(x)
	}
	b := make([]byte, x.Length)
	if _, err = packed.ReadAt(b, x.Offset); err != nil || !bytes.Equal(b, source[x.Source:]) {
		t.Fatal(err)
	}
}
