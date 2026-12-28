package selfcheck

import (
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"os"
	"path/filepath"
	"testing"
)

func TestScratchBoundaries(t *testing.T) {
	for _, what := range []string{"name", "image", "out", "work", "extra", "link"} {
		t.Run(what, func(t *testing.T) {
			parent := t.TempDir()
			old := filepath.Join(parent, "old")
			if e := os.Mkdir(old, 0700); e != nil {
				t.Fatal(e)
			}
			b, e := NewScratch(parent)
			if e != nil {
				t.Fatal(e)
			}
			if e = b.Init(Image(Gzip())); e != nil {
				t.Fatal(e)
			}
			oldFile := filepath.Join(old, "user.bin")
			if e = os.WriteFile(oldFile, []byte("reference"), 0600); e != nil {
				t.Fatal(e)
			}
			victim := oldFile
			dst := filepath.Join(b.where, what)
			switch what {
			case "name":
				if e = os.Rename(b.where, filepath.Join(parent, "moved")); e != nil {
					t.Fatal(e)
				}
				if e = os.Mkdir(b.where, 0700); e != nil {
					t.Fatal(e)
				}
				victim = filepath.Join(b.where, "probe.img")
			case "image":
				victim = filepath.Join(b.where, "probe.img")
				if e = os.Rename(victim, filepath.Join(parent, "source")); e != nil {
					t.Fatal(e)
				}
			case "extra":
				victim = dst
			case "link":
				if e = os.Symlink(oldFile, dst); e != nil {
					t.Fatal(e)
				}
			case "work", "out":
				if e = os.Rename(dst, filepath.Join(parent, "previous")); e != nil {
					t.Fatal(e)
				}
				if e = os.Symlink(old, dst); e != nil {
					t.Fatal(e)
				}
			}
			if victim != oldFile {
				if e = os.WriteFile(victim, []byte("reference"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			if what != "extra" && what != "link" {
				if e = b.Bind(&c.Request{}, true); e == nil {
					t.Fatal("accepted changed binding")
				}
			}
			if e = b.Close(); e == nil {
				t.Fatal("removed unowned material")
			}
			if what == "link" {
				if _, e = os.Readlink(dst); e != nil {
					t.Fatal(e)
				}
			}
			for _, path := range []string{oldFile, victim} {
				if a, e := os.ReadFile(path); e != nil || string(a) != "reference" {
					t.Fatal(e)
				}
			}
		})
	}
}
func TestScratchFreshOnly(t *testing.T) {
	root := t.TempDir()
	b, e := NewScratch(root)
	if e != nil {
		t.Fatal(e)
	}
	if e = b.Init(Image(Gzip())); e != nil {
		t.Fatal(e)
	}
	if e = b.Init(Image(Gzip())); !errors.Is(e, os.ErrExist) {
		t.Fatal(e)
	}
	if e = b.Register(c.PlanSpec{}); !errors.Is(e, c.ErrIdentity) {
		t.Fatal(e)
	}
	if e = b.Close(); e != nil {
		t.Fatal(e)
	}
	if a, e := os.ReadDir(root); e != nil || len(a) != 0 {
		t.Fatal(e, a)
	}
}
