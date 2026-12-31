// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/module"
)

const (
	forgectlModule = "github.com/cameronsjo/forgectl"
	sopsPackage    = forgectlModule + "/internal/sops"
	sigrelayPkg    = forgectlModule + "/internal/sigrelay"
	cliPackage     = forgectlModule + "/internal/cli"
	workflowPkg    = forgectlModule + "/internal/workflow"
)

// reportOnSignalScopes are the packages whose code runs while reportOnSignal
// is installed: the step registries `workflow run` executes (the workflow
// engine, quarantine's steps behind workflowModule, launch's steps behind
// launchModule) and the bless/trust prompts reportBlocked wraps.
var reportOnSignalScopes = []string{
	forgectlModule + "/internal/workflow",
	forgectlModule + "/internal/quarantine",
	forgectlModule + "/internal/launch",
	forgectlModule + "/internal/bless",
}

// TestStepModules_AreInReportOnSignalScopes keeps reportOnSignalScopes honest.
// It builds every module's step registry and resolves each runner to the
// package its code lives in, so a module that starts contributing steps from
// a package outside reportOnSignalScopes fails here rather than passing the
// sops check below by being left out of it.
func TestStepModules_AreInReportOnSignalScopes(t *testing.T) {
	var runners int
	for _, m := range allModules() {
		if m.Steps == nil {
			continue
		}
		for verb, def := range m.Steps(module.Deps{}) {
			if def.Runner == nil {
				t.Errorf("module %q step %q has a nil Runner", m.Name, verb)
				continue
			}
			runners++
			fn := runtime.FuncForPC(reflect.ValueOf(def.Runner).Pointer())
			if fn == nil {
				t.Errorf("module %q step %q: cannot resolve its Runner's function", m.Name, verb)
				continue
			}
			if pkg := funcPackage(fn.Name()); !slices.Contains(reportOnSignalScopes, pkg) {
				t.Errorf("module %q step %q runs %s from package %s, which is not in reportOnSignalScopes", m.Name, verb, fn.Name(), pkg)
			}
		}
	}
	if runners == 0 {
		t.Fatal("no module contributed a step runner; the check above passed vacuously")
	}
}

// funcPackage returns the import path of a runtime function name such as
// "github.com/x/y/internal/quarantine.newStripStep.func1".
func funcPackage(name string) string {
	slash := strings.LastIndex(name, "/")
	if dot := strings.Index(name[slash+1:], "."); dot >= 0 {
		return name[:slash+1+dot]
	}
	return name
}

// signalScopeCallSites pins every call to reportOnSignal or reportBlocked in
// internal/cli's own code, keyed by the top-level function that makes it. The
// import-graph check cannot see these: internal/cli imports internal/sops, so
// only a source check can keep sops out of the code they enclose.
var signalScopeCallSites = []string{
	"newWorkflowRunCmd reportOnSignal",
	"reportBlocked reportOnSignal",
	"runTrustInit reportBlocked",
	"runTrustInit reportBlocked",
	"runTrustRebuild reportBlocked",
	"runWorkflowBless reportBlocked",
}

// TestSignalScopeCallSites_DoNotUseSops parses internal/cli's non-test files
// (every build tag) and checks two things. The set of reportOnSignal and
// reportBlocked call sites matches signalScopeCallSites, so a new one has to
// be reviewed in. And the code each call puts under the handler
// (reportBlocked's closure, or the function around a reportOnSignal call)
// makes no direct call into the sops package. It sees one level only: a
// helper in internal/cli that calls sops from inside the scope is not caught. TestScanSignalScopes is its positive control.
func TestSignalScopeCallSites_DoNotUseSops(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var got []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		sites, refs, dot := scanSignalScopes(f)
		if dot {
			t.Errorf("%s dot-imports %s, which hides its calls from this check; import it by name", name, sopsPackage)
		}
		got = append(got, sites...)
		for _, r := range refs {
			t.Errorf("%s: code enclosed by the %s call in %s uses internal/sops at %s; "+
				"see the reportOnSignal doc comment in internal/cli/progstatus_unix.go",
				fset.Position(r.call), r.callee, r.fn, fset.Position(r.ref))
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, signalScopeCallSites) {
		t.Errorf("reportOnSignal/reportBlocked call sites changed:\n got  %q\n want %q\n"+
			"check the new scope cannot reach internal/sops, then update signalScopeCallSites", got, signalScopeCallSites)
	}
}

// TestScanSignalScopes is the positive control for the source check above: no
// internal/cli file with a call site imports sops today, so without it the
// sops half of that check would never run.
func TestScanSignalScopes(t *testing.T) {
	const withSops = `package cli

import sopspkg "github.com/cameronsjo/forgectl/internal/sops"

func prompt(r any) error {
	sopspkg.Outside()
	return reportBlocked(r, "m", func() error { sopspkg.Foo(); return nil })
}
`
	const onSignal = `package cli

import sopspkg "github.com/cameronsjo/forgectl/internal/sops"

func g(r any) { stop := reportOnSignal(r, "n"); sopspkg.Foo(); stop() }
`
	cases := []struct {
		name     string
		src      string
		wantSite string
		wantRefs int
		wantDot  bool
	}{
		{"sops call in scope", withSops, "prompt reportBlocked", 1, false},
		{"no sops call in scope", strings.Replace(withSops, "sopspkg.Foo(); ", "", 1), "prompt reportBlocked", 0, false},
		{"dot import", strings.Replace(withSops, "import sopspkg", "import .", 1), "prompt reportBlocked", 0, true},
		// reportOnSignal puts the whole enclosing function under the handler,
		// the path newWorkflowRunCmd relies on.
		{"reportOnSignal scope is the enclosing function", onSignal, "g reportOnSignal", 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "x.go", tc.src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			sites, refs, dot := scanSignalScopes(f)
			if want := []string{tc.wantSite}; !slices.Equal(sites, want) {
				t.Errorf("sites = %q, want %q", sites, want)
			}
			if len(refs) != tc.wantRefs {
				t.Errorf("got %d sops refs, want %d", len(refs), tc.wantRefs)
			}
			// The flagged selector is the call inside the scope, never
			// sopspkg.Outside before it.
			for _, r := range refs {
				if at := tc.src[fset.Position(r.ref).Offset:]; !strings.HasPrefix(at, "sopspkg.Foo") {
					t.Errorf("flagged %.20q, want sopspkg.Foo", at)
				}
			}
			if dot != tc.wantDot {
				t.Errorf("dot import = %v, want %v", dot, tc.wantDot)
			}
		})
	}
}

// signalScopeRef is a sops selector inside a reportOnSignal/reportBlocked scope.
type signalScopeRef struct {
	fn, callee string
	call, ref  token.Pos
}

// scanSignalScopes returns f's reportOnSignal/reportBlocked call sites as
// "<top-level func> <callee>", the first sops selector in each call's
// signalScope, and whether f dot-imports sops.
func scanSignalScopes(f *ast.File) (sites []string, refs []signalScopeRef, dotImport bool) {
	sopsName := importName(f, sopsPackage)
	dotImport = sopsName == "."
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		var stack []ast.Node
		ast.Inspect(fd, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, n)
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := call.Fun.(*ast.Ident)
			if !ok || (id.Name != "reportOnSignal" && id.Name != "reportBlocked") {
				return true
			}
			sites = append(sites, fd.Name.Name+" "+id.Name)
			if sopsName == "" || dotImport {
				return true
			}
			if ref := findSelector(signalScope(id.Name, call, stack), sopsName); ref.IsValid() {
				refs = append(refs, signalScopeRef{fn: fd.Name.Name, callee: id.Name, call: call.Pos(), ref: ref})
			}
			return true
		})
	}
	return sites, refs, dotImport
}

// importName returns the name f uses for path, or "" when f does not import it.
func importName(f *ast.File, path string) string {
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err != nil || p != path {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		return path[strings.LastIndex(path, "/")+1:]
	}
	return ""
}

// signalScope returns the code that runs under the handler a call installs:
// for reportBlocked, its function-literal argument; otherwise (reportOnSignal,
// or a reportBlocked handed a named func) the function that encloses the call.
func signalScope(callee string, call *ast.CallExpr, stack []ast.Node) ast.Node {
	if callee == "reportBlocked" && len(call.Args) == 3 {
		if lit, ok := call.Args[2].(*ast.FuncLit); ok {
			return lit
		}
	}
	return enclosingFunc(stack)
}

// enclosingFunc returns the innermost function literal or declaration on stack,
// below its top (the call itself).
func enclosingFunc(stack []ast.Node) ast.Node {
	for i := len(stack) - 2; i >= 0; i-- {
		switch stack[i].(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return stack[i]
		}
	}
	return nil
}

// findSelector returns the position of the first pkg.X selector in n.
func findSelector(n ast.Node, pkg string) token.Pos {
	pos := token.NoPos
	if n == nil {
		return pos
	}
	ast.Inspect(n, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && pos == token.NoPos {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == pkg {
				pos = sel.Pos()
			}
		}
		return pos == token.NoPos
	})
	return pos
}

// TestReportOnSignalScopes_CannotReachSops pins that no code reportOnSignal
// encloses can reach internal/sops (cameronsjo/forgectl#1406).
//
// sops's plaintext guard (armPlaintextGuard in internal/sops/signal.go)
// deletes decrypted plaintext on SIGINT/SIGTERM. reportOnSignal re-raises with
// signal.Stop, not signal.Reset, so a guard subscribed beside it still gets the
// signal, but which of the two handles it first then decides whether the
// plaintext is gone before forgectl dies. Read the reportOnSignal doc comment
// in progstatus_unix.go before letting such a path in.
//
// internal/sigrelay is reachable today (workflow and quarantine use it through
// internal/gitenv) and is deliberately not forbidden here: it holds no secret,
// and its cancel re-raises into whatever handler is still subscribed, which is
// the composition reportOnSignal is built for.
//
// reportOnSignal is installed on every unix, and an import can sit behind a
// build constraint, so the graph is checked for each GOOS forgectl ships on.
func TestReportOnSignalScopes_CannotReachSops(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			checkSopsUnreachable(t, goos)
		})
	}
}

func checkSopsUnreachable(t *testing.T, goos string) {
	t.Helper()
	graph := importGraph(t, goos, append([]string{cliPackage}, reportOnSignalScopes...)...)

	// Positive control: internal/cli imports internal/sops (env.go,
	// sops_edit.go). If the query cannot see that edge, a clean result below
	// proves nothing.
	if importPath(graph, cliPackage, sopsPackage) == nil {
		t.Fatalf("no import path from %s to %s; the go list query is not seeing real edges", cliPackage, sopsPackage)
	}
	// Multi-hop control: workflow reaches sigrelay only indirectly (today via
	// sandbox and gitenv), so the walk must follow transitive edges.
	if chain := importPath(graph, workflowPkg, sigrelayPkg); len(chain) < 3 {
		t.Fatalf("import path %v from %s to %s is not multi-hop; the graph walk is not seeing transitive edges", chain, workflowPkg, sigrelayPkg)
	}

	for _, pkg := range reportOnSignalScopes {
		if _, ok := graph[pkg]; !ok {
			t.Errorf("go list did not report %s; was it moved or renamed?", pkg)
			continue
		}
		if chain := importPath(graph, pkg, sopsPackage); chain != nil {
			t.Errorf("%s reaches %s while reportOnSignal is installed, via %s.\n"+
				"sops's plaintext guard and reportOnSignal would then both handle SIGINT/SIGTERM, "+
				"and their order decides whether decrypted plaintext is removed. "+
				"See the reportOnSignal doc comment in internal/cli/progstatus_unix.go.",
				pkg, sopsPackage, strings.Join(chain, " -> "))
		}
	}
}

// importGraph returns the non-test import graph of pkgs and every package they
// depend on when built for goos, keyed by import path.
func importGraph(t *testing.T, goos string, pkgs ...string) map[string][]string {
	t.Helper()
	args := append([]string{"list", "-deps", "-f", "{{.ImportPath}}{{range .Imports}} {{.}}{{end}}"}, pkgs...)
	//nolint:gosec // G204: package paths from constants in this file.
	cmd := exec.CommandContext(t.Context(), "go", args...)
	// The pinned variables mirror pinnedGoEnv in internal/exec's
	// module_files_test.go: nothing ambient may change what go list reports.
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GO111MODULE=on", "GOTOOLCHAIN=local", "GOENV=off",
		"CGO_ENABLED=0", "GOOS="+goos)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("GOOS=%s go list -deps: %v: %s", goos, err, stderr.String())
	}
	graph := map[string][]string{}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		graph[fields[0]] = fields[1:]
	}
	if len(graph) < len(pkgs)+1 {
		t.Fatalf("go list -deps returned %d packages for %d roots; the query did not run", len(graph), len(pkgs))
	}
	return graph
}

// importPath returns the shortest import chain from src to dst, or nil when
// dst is not in src's dependency closure.
func importPath(graph map[string][]string, src, dst string) []string {
	prev := map[string]string{src: ""}
	queue := []string{src}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == dst {
			var chain []string
			for p := cur; p != ""; p = prev[p] {
				chain = append(chain, p)
			}
			slices.Reverse(chain)
			return chain
		}
		for _, next := range graph[cur] {
			if _, seen := prev[next]; !seen {
				prev[next] = cur
				queue = append(queue, next)
			}
		}
	}
	return nil
}
