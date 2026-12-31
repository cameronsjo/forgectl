package cli

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// TestParseBackendKind_IsAClosedSet keeps the manager from being guessed at.
// A surface launch creates a workspace and starts a session in it; choosing
// the manager on the operator's behalf is choosing where their work appears.
func TestParseBackendKind_IsAClosedSet(t *testing.T) {
	accepted := map[string]backend.Kind{
		"herdr": backend.KindHerdr,
		"hc":    backend.KindHc,
	}
	for name, want := range accepted {
		t.Run(name, func(t *testing.T) {
			got, err := parseBackendKind(name)
			if err != nil {
				t.Fatalf("parseBackendKind(%q) = %v, want %v", name, err, want)
			}
			if got != want {
				t.Errorf("parseBackendKind(%q) = %v, want %v", name, got, want)
			}
		})
	}

	// No prefix, no case folding, no whitespace tolerance, no detection.
	for _, name := range []string{"", "tmux", "HC", "hc ", "cmux", "rex", "screen", "auto", "tmux,cmux"} {
		t.Run("refuses "+name, func(t *testing.T) {
			if _, err := parseBackendKind(name); !errors.Is(err, errUnknownBackend) {
				t.Errorf("parseBackendKind(%q) = %v, want errUnknownBackend", name, err)
			}
		})
	}
}

// TestParseBackendKind_RefusalNeverEchoesTheName keeps command-line input out
// of a terminal-rendered message.
func TestParseBackendKind_RefusalNeverEchoesTheName(t *testing.T) {
	hostile := "\x1b[2Kscreen"
	_, err := parseBackendKind(hostile)
	if err == nil {
		t.Fatal("a bogus backend name was accepted")
	}
	if strings.Contains(err.Error(), hostile) || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("the refusal echoed the supplied name: %q", err.Error())
	}
}

// TestSurfaceAdapterFor_DrivesNativeBackendsAndRefusesLegacy pins the honest
// state of this build (#1518): hc is the only native surface, the
// legacy herdr name returns an actionable error pointing to its plugin, and an
// unrecognised name reports errUnknownBackend.
func TestSurfaceAdapterFor_DrivesNativeBackendsAndRefusesLegacy(t *testing.T) {
	driven := map[string]backend.Kind{
		"hc": backend.KindHc,
	}
	for name, want := range driven {
		t.Run(name, func(t *testing.T) {
			adapter, err := surfaceAdapterFor(name)
			if errors.Is(err, errBackendNotImplemented) {
				t.Fatalf("%s reported as unimplemented; this build drives it", name)
			}
			if errors.Is(err, errUnknownBackend) {
				t.Fatalf("%s reported as an unknown backend", name)
			}
			if err != nil {
				if !errors.Is(err, errBackendUnavailable) {
					t.Fatalf("surfaceAdapterFor(%s) = %v, want an adapter or errBackendUnavailable", name, err)
				}
				return
			}
			if adapter == nil {
				t.Fatalf("surfaceAdapterFor(%s) returned no adapter and no error", name)
			}
			if adapter.Kind() != want {
				t.Errorf("adapter.Kind() = %v, want %v", adapter.Kind(), want)
			}
			if _, err := backend.RequireCapabilities(adapter); err != nil {
				t.Errorf("the %s adapter does not satisfy Capabilities: %v", name, err)
			}
		})
	}

	for _, legacy := range []string{"herdr"} {
		t.Run("legacy "+legacy, func(t *testing.T) {
			adapter, err := surfaceAdapterFor(legacy)
			if adapter != nil {
				t.Errorf("surfaceAdapterFor(%s) returned a non-nil adapter", legacy)
			}
			if !errors.Is(err, errBackendNotImplemented) || !errors.Is(err, errLegacyBackend) {
				t.Fatalf("surfaceAdapterFor(%s) = %v, want errBackendNotImplemented + errLegacyBackend", legacy, err)
			}
			if !strings.Contains(err.Error(), "plugin") {
				t.Errorf("legacy refusal should mention the plugin: %q", err.Error())
			}
		})
	}

	// And an unrecognised name still reports itself as one.
	if _, err := surfaceAdapterFor("screen"); !errors.Is(err, errUnknownBackend) {
		t.Errorf("an unknown backend = %v, want errUnknownBackend", err)
	}
}

// TestSurfaceAdapterFor_RemovedNameReadsAsUnknown: a removed surface name is
// refused exactly as a name that never existed, and the refusal names hc.
func TestSurfaceAdapterFor_RemovedNameReadsAsUnknown(t *testing.T) {
	_, unknown := surfaceAdapterFor("screen")
	for _, name := range []string{"tmux", "cmux", "rex"} {
		_, removed := surfaceAdapterFor(name)
		if !errors.Is(removed, errUnknownBackend) || removed.Error() != unknown.Error() {
			t.Fatalf("%s = %v, an unknown name = %v; want the same errUnknownBackend", name, removed, unknown)
		}
		if !strings.Contains(removed.Error(), "hc") {
			t.Errorf("the %s refusal does not name hc: %q", name, removed.Error())
		}
		worker := checkWorkerSurface(name)
		if !errors.Is(worker, errUnknownWorkerSurface) || !strings.Contains(worker.Error(), "hc") {
			t.Errorf("checkWorkerSurface(%s) = %v, want the unknown-surface error naming hc", name, worker)
		}
	}
}

// TestSurfaceLaunchWorktree_RemovedNameReadsAsUnknown: a worker launch
// refuses a removed surface name exactly as a name that never existed, with
// and without --parent.
//
// Mutation that turns it red: list a removed name beside herdr in
// runWorkerLaunch.
func TestSurfaceLaunchWorktree_RemovedNameReadsAsUnknown(t *testing.T) {
	launchErr := func(t *testing.T, name string, extra ...string) error {
		t.Helper()
		cmd := newSurfaceLaunchCmd(module.Deps{})
		cmd.SetArgs(append([]string{".", "--surface", name, "--worktree", "f/x", "--name", "x"}, extra...))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil {
			t.Fatalf("launch --worktree --surface %s %v was accepted", name, extra)
		}
		return err
	}
	for _, extra := range [][]string{nil, {"--parent", "t7"}} {
		unknown := launchErr(t, "screen", extra...)
		for _, name := range []string{"tmux", "cmux", "rex"} {
			removed := launchErr(t, name, extra...)
			if removed.Error() != unknown.Error() || ExitCode(removed) != ExitCode(unknown) {
				t.Errorf("%s %v = %v (exit %d), an unknown name = %v (exit %d); want the same",
					name, extra, removed, ExitCode(removed), unknown, ExitCode(unknown))
			}
		}
	}
}

// TestTheSurfaceFlagHelpNamesExactlyTheDrivenBackends ties the operator-facing
// roster to the code that decides it.
func TestTheSurfaceFlagHelpNamesExactlyTheDrivenBackends(t *testing.T) {
	flag := newSurfaceLaunchCmd(module.Deps{}).Flags().Lookup("surface")
	if flag == nil {
		t.Fatal("the launch command has no --surface flag")
	}
	help := flag.Usage

	for _, name := range []string{"tmux", "herdr", "hc"} {
		_, err := surfaceAdapterFor(name)
		driven := !errors.Is(err, errBackendNotImplemented) && !errors.Is(err, errUnknownBackend)
		named := strings.Contains(help, name)

		switch {
		case driven && !named:
			t.Errorf("%s is driven but --surface's help does not name it: %q", name, help)
		case !driven && named:
			t.Errorf("%s is not implemented but --surface's help advertises it: %q", name, help)
		}
	}
}
