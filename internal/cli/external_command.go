package cli

import (
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/meta"
)

// topLevelCandidate is an unknown, extension-eligible top-level verb and the
// exact argv suffix that followed it. Host-owned leading --no-icons flags are
// deliberately absent from suffix.
type topLevelCandidate struct {
	verb   string
	suffix []string
}

// externalCommandRuntime is the process boundary for Rung B. Execute supplies
// the OS functions; tests inject inert functions so syscall.Exec never replaces
// the test process.
type externalCommandRuntime struct {
	executable   func() (string, error)
	evalSymlinks func(string) (string, error)
	lookPath     func(string) (string, error)
	exec         func(string, []string, []string) error
	environ      func() []string
	stderr       io.Writer
}

func defaultExternalCommandRuntime() externalCommandRuntime {
	return externalCommandRuntime{
		executable:   os.Executable,
		evalSymlinks: filepath.EvalSymlinks,
		lookPath:     osexec.LookPath,
		exec:         syscall.Exec,
		environ:      os.Environ,
		stderr:       os.Stderr,
	}
}

var currentExternalCommandRuntime = defaultExternalCommandRuntime

// companionVerbs are first-party standalone Rung B companion binaries shipped
// alongside forgectl (`forgectl-docs`, `forgectl-sessions`). Execute dispatches
// them before loading config.toml or constructing the Cobra module tree so
// invocations pay neither a double config parse nor full command-tree init.
var companionVerbs = map[string]bool{
	"docs":     true,
	"sessions": true,
}

func tryCompanionFastPath(args []string, rt externalCommandRuntime) (bool, error) {
	for i, token := range args {
		switch {
		case token == "--":
			return false, nil
		case token == "--no-icons" || strings.HasPrefix(token, "--no-icons="):
			continue
		case token == "-" || token == "" || isFlag(token):
			return false, nil
		}
		if !companionVerbs[token] {
			return false, nil
		}
		return rt.runExternalCommand(topLevelCandidate{
			verb:   token,
			suffix: append([]string(nil), args[i+1:]...),
		})
	}
	return false, nil
}

// tryExtensionRungs applies top-level dispatch precedence once: registered
// commands, aliases, and lazy Cobra builtins win before Rung B external
// commands.
func tryExtensionRungs(root *cobra.Command, args []string, runtime externalCommandRuntime) (bool, error) {
	candidate, ok := unknownTopLevelCandidate(root, args)
	if !ok {
		return false, nil
	}

	return runtime.runExternalCommand(candidate)
}

// unknownTopLevelCandidate accepts only an unknown top-level verb, optionally
// preceded by the host's inert --no-icons flag. All other leading flags, the
// -- sentinel, path-shaped tokens, empty input, and bare "-" retain the
// existing Cobra/TUI behavior without probing PATH.
func unknownTopLevelCandidate(root *cobra.Command, args []string) (topLevelCandidate, bool) {
	for i, token := range args {
		switch {
		case token == "--":
			return topLevelCandidate{}, false
		case token == "--no-icons" || strings.HasPrefix(token, "--no-icons="):
			continue
		case token == "-" || token == "" || isFlag(token):
			return topLevelCandidate{}, false
		}

		if strings.ContainsAny(token, `/\`) {
			return topLevelCandidate{}, false
		}
		if builtinVerbs[token] || findChild(root, token) != nil {
			return topLevelCandidate{}, false
		}

		return topLevelCandidate{
			verb:   token,
			suffix: append([]string(nil), args[i+1:]...),
		}, true
	}

	return topLevelCandidate{}, false
}

// runExternalCommand implements Rung B. It checks the running forgectl binary's
// own directory (and symlink target directory) before falling back to PATH so
// LaunchAgents with minimal PATH and Homebrew cask installs always resolve the
// matching companion binary. Lookup errors (including exec.ErrDot) and relative
// results are ordinary misses. Once an absolute executable has been resolved,
// an exec return is terminal: report it once and fail closed.
func (rt externalCommandRuntime) runExternalCommand(candidate topLevelCandidate) (bool, error) {
	binName := meta.AppName + "-" + candidate.verb
	path := rt.resolveBinary(binName)
	if path == "" {
		return false, nil
	}

	argv := make([]string, 1, len(candidate.suffix)+1)
	argv[0] = path
	argv = append(argv, candidate.suffix...)
	environ := append([]string(nil), rt.environ()...)

	err := rt.exec(path, argv, environ)
	if err != nil {
		// The exec error is the caller's identity-bearing result; an unavailable
		// diagnostic writer must not replace or wrap it.
		// SafeLine, so the diagnostic is one inert physical line: the text comes
		// from a third-party extension binary, which is exactly the source with
		// no reason to be trusted with the operator's cursor.
		_, _ = fmt.Fprintln(rt.stderr, safeText(meta.AppName+": "+err.Error()))
	}
	return true, err
}

func (rt externalCommandRuntime) resolveBinary(binName string) string {
	if rt.executable != nil {
		if self, err := rt.executable(); err == nil && filepath.IsAbs(self) {
			if cand := siblingExecutable(filepath.Dir(self), binName); cand != "" {
				return cand
			}
			if rt.evalSymlinks != nil {
				if realSelf, err := rt.evalSymlinks(self); err == nil && filepath.IsAbs(realSelf) {
					if cand := siblingExecutable(filepath.Dir(realSelf), binName); cand != "" {
						return cand
					}
				}
			}
		}
	}
	if rt.lookPath != nil {
		if path, err := rt.lookPath(binName); err == nil && filepath.IsAbs(path) {
			return path
		}
	}
	return ""
}

func siblingExecutable(dir, binName string) string {
	cand := filepath.Join(dir, binName)
	if isExternalExecutableFile(cand) {
		return cand
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(binName), ".exe") {
		if exeCand := cand + ".exe"; isExternalExecutableFile(exeCand) {
			return exeCand
		}
	}
	return ""
}

func isExternalExecutableFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	fi, err := os.Stat(path) //nolint:gosec // G703: path is an os.Executable sibling candidate
	if err != nil || fi.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return fi.Mode().Perm()&0o111 != 0
}
