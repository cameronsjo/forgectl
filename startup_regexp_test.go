package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// eagerPatternsAllowed are the paths, relative to the repo root and
// slash-separated, that may still compile a pattern in package init. An entry
// ending in "/" covers a directory; any other covers one file.
//
// The desk, resume and runview entries are forgectl's own and still cost start
// time; delete an entry when its patterns move to lazyregexp. The rest are not
// linked into forgectl.
var eagerPatternsAllowed = []string{
	"internal/cli/desk_asks_remote.go",
	"internal/cli/desk_layout.go",
	"internal/cli/desk_lens_unix.go",
	"internal/desk/",
	"internal/resume/",
	"internal/runview/lens.go",
	"internal/tui/desk_failtail_unix.go",

	"internal/docs/",             // forgectl-docs
	"internal/theme/palettegen/", // a generator
}

func eagerPatternAllowed(path string) bool {
	return slices.ContainsFunc(eagerPatternsAllowed, func(entry string) bool {
		return path == entry || strings.HasSuffix(entry, "/") && strings.HasPrefix(path, entry)
	})
}

// initPatterns returns the position of every regexp.Compile, MustCompile or
// POSIX variant that file runs in package init: in a package-level var, or in
// an init function. One inside a function literal counts only when the literal is
// called on the spot. It does not follow calls to named functions, so a pattern
// built by a helper that package init calls is missed.
func initPatterns(file *ast.File) []token.Pos {
	aliases := importAliases(file, "regexp")
	var found []token.Pos
	var inspect func(n ast.Node) bool
	inspect = func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if lit, ok := call.Fun.(*ast.FuncLit); ok {
			ast.Inspect(lit.Body, inspect)
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && aliases[pkg.Name] && strings.Contains(sel.Sel.Name, "Compile") {
			found = append(found, call.Pos())
		}
		return true
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			ast.Inspect(d, inspect)
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.Name == "init" && d.Body != nil {
				ast.Inspect(d.Body, inspect)
			}
		}
	}
	return found
}

// TestPackagePatternsAreLazy keeps package-level regexps out of package init.
// Every forgectl command pays for those before main runs, --version included
// (forgectl#1512). Declare one with lazyregexp.New instead.
func TestPackagePatternsAreLazy(t *testing.T) {
	fset := token.NewFileSet()
	used := map[string]bool{}
	checked := 0
	err := filepath.WalkDir("internal", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		checked++
		slashed := filepath.ToSlash(path)
		for _, pos := range initPatterns(file) {
			if eagerPatternAllowed(slashed) {
				for _, entry := range eagerPatternsAllowed {
					if strings.HasPrefix(slashed, entry) {
						used[entry] = true
					}
				}
				continue
			}
			t.Errorf("%s: a regexp compiled in package init slows every forgectl command; use lazyregexp.New", fset.Position(pos))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no Go files found under internal")
	}
	for _, entry := range eagerPatternsAllowed {
		if !used[entry] {
			t.Errorf("%s compiles no regexp in package init any more; delete it from eagerPatternsAllowed", entry)
		}
	}
}

func TestInitPatterns(t *testing.T) {
	const src = `package p

import re "regexp"

var direct = re.MustCompile("a")

var (
	table = map[string]*re.Regexp{"b": re.MustCompilePOSIX("b")}
	lazy  = func() *re.Regexp { return re.MustCompile("c") }
	quote = re.QuoteMeta("d")
)

func init() { _, _ = re.Compile("e") }

func use() { re.MustCompile("f") }

var called = func() *re.Regexp { return re.MustCompile("g") }()
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, pos := range initPatterns(file) {
		lines = append(lines, fset.Position(pos).Line)
	}
	if want := []int{5, 8, 13, 17}; !slices.Equal(lines, want) {
		t.Errorf("initPatterns found lines %v, want %v", lines, want)
	}
}
