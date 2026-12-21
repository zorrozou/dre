package dre

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	ft "github.com/zorrozou/dre/pkg/fsdrivertest"
)

// Exercise every built-in through the same public harness available to add-ons.
// The optional positive set is generated and destroyed by test/driverfixtures.py.
func TestDriverFixtures(t *testing.T) {
	dir := os.Getenv("DRE_DRIVER_FIXTURES")
	for _, d := range builtins() {
		name := d.Spec().Name
		t.Run(name, func(t *testing.T) {
			if dir == "" {
				// A formatted-looking prefix must never be inferred from zeroes.
				if _, ok := d.(f.MultiDevice); ok && name == "overlay" {
					return
				}
				reader, e := f.ReaderView("data", "1", bytes.NewReader(make([]byte, 1<<20)), 1<<20, nil)
				if e != nil {
					t.Fatal(e)
				}
				vol, e := f.NewVolume("empty", "1", []f.Member{{ID: "data", Role: "data", Size: 1 << 20, Version: "1", View: reader}})
				if e != nil {
					t.Fatal(e)
				}
				if _, e = ft.Check(t.Context(), d, vol, ft.Options{Expect: ft.NotMatched}); e != nil {
					t.Fatal(e)
				}
				return
			}
			if os.Getenv("DRE_REMOTE_LAB") != "1" || !filepath.IsAbs(dir) {
				t.Fatal("requires lab fixtures")
			}
			root := filepath.Join(dir, name)
			inputs, e := os.ReadDir(root)
			if e != nil {
				t.Fatal(e)
			}
			var members []f.Member
			for _, entry := range inputs {
				id, role, ok := strings.Cut(entry.Name(), ".")
				if !ok || !entry.Type().IsRegular() {
					t.Fatal(entry)
				}
				fd, e := os.Open(filepath.Join(root, entry.Name()))
				if e != nil {
					t.Fatal(e)
				}
				defer fd.Close()
				st, e := fd.Stat()
				if e != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 1<<30 {
					t.Fatal(entry, e)
				}
				v, e := f.ReaderView(id, "1", fd, st.Size(), nil)
				if e != nil {
					t.Fatal(e)
				}
				members = append(members, f.Member{ID: id, Role: role, Size: st.Size(), Version: "1", View: v})
			}
			v, e := f.NewVolume(name, "1", members)
			if e != nil {
				t.Fatal(e)
			}
			r, e := ft.Check(t.Context(), d, v, ft.Options{BatchSize: 8, MaxReadBytes: 1 << 30})
			t.Logf("FS04c %s objects=%d issues=%d batches=%d fresh=%d read=%d", name, r.Objects, r.Issues, r.Batches, r.Reopens, r.ReadBytes)
			if e != nil {
				t.Fatal(e)
			}
			if r.Objects == 0 || r.Batches != r.Reopens {
				t.Fatal(r)
			}
		})
	}
}
