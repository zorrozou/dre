package driver

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Verify the public declaration behind each matrix link. References to a
// comment, an internal helper, a stale package or the wrong receiver fail.
func exportedSignatures(name string) (map[string]bool, error) {
	file, e := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
	if e != nil {
		return nil, e
	}
	keys := map[string]bool{}
	pkg := file.Name.Name + "."
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if t, ok := spec.(*ast.TypeSpec); ok && t.Name.IsExported() {
					keys[pkg+t.Name.Name] = true
				}
			}
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			suffix := d.Name.Name
			if d.Recv != nil {
				recv := d.Recv.List[0].Type
				if ptr, ok := recv.(*ast.StarExpr); ok {
					recv = ptr.X
				}
				switch e := recv.(type) {
				case *ast.IndexExpr:
					recv = e.X
				case *ast.IndexListExpr:
					recv = e.X
				}
				typ, ok := recv.(*ast.Ident)
				if !ok || !typ.IsExported() {
					continue
				}
				suffix = typ.Name + "." + suffix
			}
			keys[pkg+suffix] = true
		}
	}
	return keys, nil
}

func TestPublicMethodLinks(t *testing.T) {
	root := filepath.Join("..", "..")
	data, e := os.ReadFile(filepath.Join(root, "docs", "FS_METHODS.md"))
	if e != nil {
		t.Fatal(e)
	}
	_, table, ok := strings.Cut(string(data), "## 公共入口\n")
	if !ok {
		t.Fatal("missing public entry points")
	}
	table, _, ok = strings.Cut(table, "## 逐项对应\n")
	if !ok {
		t.Fatal("missing input matrix")
	}
	found := map[string]bool{}
	for _, line := range strings.Split(table, "\n") {
		if !strings.HasPrefix(line, "| \x60") {
			continue
		}
		cells := strings.Split(line, " | ")
		if len(cells) != 4 {
			t.Fatal(line)
		}
		key, source, ok := strings.Cut(cells[1], "\x60](../")
		key = strings.TrimPrefix(key, "[\x60")
		source = strings.TrimSuffix(source, ")")
		if !ok || found[key] || !strings.HasPrefix(source, "pkg/") || strings.Contains(source, "..") ||
			!filepath.IsLocal(source) || !strings.HasSuffix(source, ".go") || strings.HasSuffix(source, "_test.go") {
			t.Fatalf("invalid public link %s", line)
		}
		exported, e := exportedSignatures(filepath.Join(root, filepath.FromSlash(source)))
		if e != nil {
			t.Fatal(e)
		}
		if !exported[key] {
			t.Errorf("%s is not declared by %s", key, source)
		}
		found[key] = true
	}
	if len(found) < 22 {
		t.Fatal("lost public declarations", len(found))
	}
	t.Logf("%d public declarations", len(found))
}
