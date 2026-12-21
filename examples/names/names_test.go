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
