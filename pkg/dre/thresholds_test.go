package dre

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMinimumScoreCopied(t *testing.T) {
	root := t.TempDir()
	level := 93
	q := Request{Source: filepath.Join(root, "src"), Work: filepath.Join(root, "work"), Output: filepath.Join(root, "out"), Drivers: []string{"gzip"}, CarveFilter: &CarveFilter{MinConfidence: &level}}
	if err := os.WriteFile(q.Source, []byte("independent sample"), 0400); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{q.Work, q.Output} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	p, err := Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	level = 74
	q.CarveFilter.MinGrade = "verified"
	if p.Request.CarveFilter.MinGrade != "" || *p.Request.CarveFilter.MinConfidence != 93 {
		t.Fatal("the caller mutated the approved plan")
	}
}
