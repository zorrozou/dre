// A module can retain byte and UTF-16 path evidence without host conversion.
package names_test

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	"testing"
)

func TestDirectory(t *testing.T) {
	var root names.Path
	parent, ok := root.Child("old-\xff")
	if !ok {
		t.Fatal("directory")
	}
	child, ok := parent.Child("good")
	if !ok {
		t.Fatal("file")
	}
	proof := f.Link{Parent: "5", Visibility: f.Visible, Proven: true, Reason: "verified parent reference"}
	hint := f.Named(proof, child)
	if hint.Proven || hint.Original.Hex != "6f6c642dff/676f6f64" || !hint.Original.Matches(hint.Path) {
		t.Fatal(hint)
	}
	// An actual name may look exactly like a computed label.
	literal, _ := root.Child(parent.String())
	exact, _ := literal.Child("good")
	if other := f.Named(proof, exact); !other.Proven || other.Path != hint.Path || other == hint {
		t.Fatal(other)
	}
	// Preserve genuine U+FFFD. Isolated surrogate code units stay separate.
	valid, _ := root.Append("\xff\xfd", names.UTF16BE)
	damaged, _ := root.Append("\xd8\x00", names.UTF16BE)
	if !valid.Exact() || valid.String() != "�" || damaged.Exact() || damaged.Original().Hex != "d800" {
		t.Fatal(valid, damaged)
	}
	proof.Proven = false
	if f.Named(proof, exact).Proven {
		t.Fatal("unverified parent upgraded")
	}
}

func TestOSTAIdentifiers(t *testing.T) {
	var root names.Path
	p, ok := root.Append("\x08caf\xe9", names.OSTACS0)
	if !ok || !p.Exact() || p.String() != "café" {
		t.Fatal(p)
	}
	q, ok := p.Append("\x10\x68\x11", names.OSTACS0)
	if !ok || !q.Exact() || q.String() != "café/树" {
		t.Fatal(q)
	}
	unsafe, ok := q.Append("\x08a:b", names.OSTACS0)
	if !ok || unsafe.Exact() || unsafe.Original().Hex != "08636166e9/106811/08613a62" || !unsafe.Original().Matches(unsafe.String()) {
		t.Fatal(unsafe)
	}
	for _, raw := range []string{"", "\x08", "\x08.", "\x08..", "\x10\x00/", "\x10\x00\x00", "\x08a\x00", "\x08a/", "\x10Z", "\x09a"} {
		if _, ok := p.Append(raw, names.OSTACS0); ok {
			t.Fatal(raw)
		}
	}
}
