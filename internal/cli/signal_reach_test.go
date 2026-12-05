// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	forgectlModule = "github.com/cameronsjo/forgectl"
	sopsPackage    = forgectlModule + "/internal/sops"
	cliPackage     = forgectlModule + "/internal/cli"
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

// stepModules names every module in allModules that contributes a step
// registry, with the package that registry comes from. It must list each one,
// so a new contribution cannot run under reportOnSignal without being added
// to reportOnSignalScopes.
var stepModules = map[string]string{
	"launch":   forgectlModule + "/internal/launch",
	"workflow": forgectlModule + "/internal/quarantine",
}

// TestStepModules_AreInReportOnSignalScopes keeps reportOnSignalScopes honest:
// a module that starts contributing steps fails here until its package is
// named, rather than passing the sops check below by being left out of it.
func TestStepModules_AreInReportOnSignalScopes(t *testing.T) {
	for _, m := range allModules() {
		if m.Steps == nil {
			continue
		}
		pkg, ok := stepModules[m.Name]
		if !ok {
			t.Errorf("module %q contributes workflow steps but is not in stepModules; name its package there and in reportOnSignalScopes", m.Name)
			continue
		}
		if !slices.Contains(reportOnSignalScopes, pkg) {
			t.Errorf("module %q's step package %s is not in reportOnSignalScopes", m.Name, pkg)
		}
	}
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
	cmd.Env = append(os.Environ(), "GOOS="+goos)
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
