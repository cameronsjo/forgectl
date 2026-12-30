package privdir_test

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

func TestOpenChildDirRootIntraRootSymlinkPolicy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}
	base := t.TempDir()
	realChild := filepath.Join(base, "real")
	if err := os.Mkdir(realChild, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(base, "linked")); err != nil {
		t.Fatal(err)
	}
	root, err := privdir.OpenDirRoot(base)
	if err != nil {
		t.Fatalf("OpenDirRoot: %v", err)
	}
	defer func() { _ = root.Close() }()

	if child, _, err := privdir.OpenChildDirRoot(root, "linked", false); !errors.Is(err, privdir.ErrNotADirectory) {
		if child != nil {
			_ = child.Close()
		}
		t.Errorf("OpenChildDirRoot(allowIntraRootSymlink=false) = %v, want ErrNotADirectory", err)
	}

	child, info, err := privdir.OpenChildDirRoot(root, "linked", true)
	if err != nil || !info.IsDir() {
		t.Fatalf("OpenChildDirRoot(allowIntraRootSymlink=true) = %v, info=%v", err, info)
	}
	_ = child.Close()
}

func TestPinDirRoot_IsTheOnlyPathRootOpener(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	inPin := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Clean(name))
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		osName := osImportName(f)
		if osName == "" {
			continue
		}
		for _, d := range f.Decls {
			where := "package scope"
			fd, isFunc := d.(*ast.FuncDecl)
			if isFunc {
				where = fd.Name.Name
			}
			var visit func(ast.Node) bool
			visit = func(n ast.Node) bool {
				hit := false
				switch n := n.(type) {
				case *ast.SelectorExpr:
					if pkg, ok := n.X.(*ast.Ident); ok && isPackageOS(pkg, osName) && n.Sel.Name == "OpenRoot" {
						hit = true
					} else {
						ast.Inspect(n.X, visit)
						return false
					}
				case *ast.Ident:
					hit = osName == "." && n.Name == "OpenRoot"
				}
				if !hit {
					return true
				}
				if where == "PinDirRoot" {
					inPin++
					return false
				}
				t.Errorf("%s: os.OpenRoot referenced in %s; open the directory with OpenDirRoot/PinDirRoot so a FIFO cannot block it",
					fset.Position(n.Pos()), where)
				return false
			}
			ast.Inspect(d, visit)
		}
	}
	if inPin != 1 {
		t.Fatalf("found %d os.OpenRoot references in PinDirRoot, want 1", inPin)
	}
}

func TestOpenChildDirRoot_IsTheOnlyChildRootOpener(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	inChild := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Clean(name))
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		osName := osImportName(f)
		for _, d := range f.Decls {
			where := "package scope"
			fd, isFunc := d.(*ast.FuncDecl)
			if isFunc {
				where = fd.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "OpenRoot" {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); ok && osName != "" && isPackageOS(pkg, osName) {
					return true
				}
				if where == "OpenChildDirRoot" {
					inChild++
					return true
				}
				t.Errorf("%s: Root.OpenRoot referenced in %s; open the child with OpenChildDirRoot so a FIFO cannot block it",
					fset.Position(sel.Pos()), where)
				return true
			})
		}
	}
	if inChild != 1 {
		t.Fatalf("found %d Root.OpenRoot references in OpenChildDirRoot, want 1", inChild)
	}
}

func isPackageOS(id *ast.Ident, osName string) bool {
	return id.Name == osName && id.Obj == nil //nolint:staticcheck // SA1019: ast.Object is the only scope signal without go/types
}

func osImportName(f *ast.File) string {
	for _, imp := range f.Imports {
		if imp.Path.Value != `"os"` {
			continue
		}
		if imp.Name == nil {
			return "os"
		}
		if imp.Name.Name == "_" {
			return ""
		}
		return imp.Name.Name
	}
	return ""
}
