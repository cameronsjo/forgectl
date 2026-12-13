//go:build unix

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/fake"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
)

// Environment names a launching or launched Claude session carries.
const (
	testClaudeSocketEnv = "CLAUDE_CODE_MESSAGING_SOCKET"
	testStateHomeEnv    = "XDG_STATE_HOME"
)

// claudeInbox listens as a Claude session's inbox socket and returns its path
// and what each connection sent. The directory is short because macOS caps a
// socket path at about 104 bytes.
func claudeInbox(t *testing.T) (string, <-chan string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "fi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 8)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			data, _ := io.ReadAll(conn)
			_ = conn.Close()
			if len(data) > 0 { // a reachability probe sends nothing
				got <- string(data)
			}
		}
	}()
	return path, got
}

// hcWorkerEnv runs an hc worker launch's real setup, build and launch steps in
// the current (launcher's) environment and returns the environment the harness
// would get. hc on PATH is a stub that fails every call, and the start goes to
// a fake backend that refuses it, so nothing runs.
func hcWorkerEnv(t *testing.T, name string, profileEnv map[string]string) []string {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: a backend stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	top := dryRunRepo(t)
	deps := dryRunDeps(t)
	deps.Cfg.Launch.Defaults.Env = profileEnv

	spec := workerSpec{target: top, name: name, branch: "feat/" + name, surface: workerSurfaceHc}
	var warn bytes.Buffer
	setup, err := prepareWorker(t.Context(), &warn, deps, spec)
	if err != nil {
		t.Fatalf("prepareWorker: %v", err)
	}
	setup.adapter = fake.New(backend.KindHc)
	steps := setup.steps(deps, spec, "Fix it.", nil, &warn)
	built, err := steps.build(top)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if _, err := steps.launch(t.Context(), built.Invocation); err == nil {
		t.Fatal("the fake hc backend started a worker")
	}
	if strings.Contains(warn.String(), "cannot message its coordinator") {
		t.Fatalf("launch notes: %s", warn.String())
	}
	return built.Invocation.Env
}

// becomeWorker swaps this process's forgectl and Claude identity for the
// worker's: the launched environment, its own inbox socket, and a state home
// other than the launcher's.
func becomeWorker(t *testing.T, env []string) {
	t.Helper()
	t.Setenv(testClaudeSocketEnv, filepath.Join(t.TempDir(), "worker.sock"))
	t.Setenv(testStateHomeEnv, t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for _, key := range []string{mail.EnvWorker, mail.EnvLedger, mail.EnvInbox, mail.EnvDrainWorker} {
		t.Setenv(key, envValue(env, key))
	}
}

// launcherSession makes this process a coordinator's Claude session.
func launcherSession(t *testing.T, socket string) (stateHome string) {
	t.Helper()
	stateHome = t.TempDir()
	t.Setenv(testStateHomeEnv, stateHome)
	t.Setenv(testClaudeSocketEnv, socket)
	for _, key := range []string{mail.EnvWorker, mail.EnvLedger, mail.EnvInbox, mail.EnvDrainWorker} {
		t.Setenv(key, "")
	}
	return stateHome
}

// TestHcWorkerEnvReachesItsCoordinator pins the environment an hc worker
// launch produces, and that `surface send coordinator` run with it posts to
// the launching session's inbox as that worker. It starts no worker.
//
// Mutations that turn it red: drop mail from prepareWorker's setup,
// req.WorkerEnv in workerSetup.steps, or the mail.register call before the
// start.
func TestHcWorkerEnvReachesItsCoordinator(t *testing.T) {
	socket, inbox := claudeInbox(t)
	stateHome := launcherSession(t, socket)

	// A profile's env must not be able to rename the worker.
	env := hcWorkerEnv(t, "w1", map[string]string{mail.EnvWorker: "other"})
	if got := envValue(env, mail.EnvWorker); got != "w1" {
		t.Errorf("%s = %q, want w1", mail.EnvWorker, got)
	}
	if got := envValue(env, mail.EnvDrainWorker); got != "1" {
		t.Errorf("%s = %q, want 1", mail.EnvDrainWorker, got)
	}
	ledger := envValue(env, mail.EnvLedger)
	if !strings.HasPrefix(ledger, filepath.Join(stateHome, "forgectl", "mail")+string(filepath.Separator)) {
		t.Fatalf("%s = %q, want the launcher's ledger under %s", mail.EnvLedger, ledger, stateHome)
	}
	if slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, testClaudeSocketEnv+"=") }) {
		t.Error("the worker env carries the launcher's inbox socket")
	}

	becomeWorker(t, env)
	out, errOut, code := runSurface(t, "", "send", "coordinator", "DONE: tests pass")
	if code != 0 || !strings.Contains(out, " to coordinator") {
		t.Fatalf("send: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	select {
	case frame := <-inbox:
		if !strings.Contains(frame, "from=w1 to=coordinator") || !strings.Contains(frame, "DONE: tests pass") {
			t.Fatalf("the coordinator got %q", frame)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing reached the coordinator's inbox")
	}
}

// TestWorkerOfANonClaudeLauncher: a launcher with no inbox gives its worker no
// name and no ledger, and the worker's send says there is no coordinator.
func TestWorkerOfANonClaudeLauncher(t *testing.T) {
	stateHome := launcherSession(t, "")
	env := hcWorkerEnv(t, "w1", nil)
	for _, key := range []string{mail.EnvWorker, mail.EnvLedger} {
		if got := envValue(env, key); got != "" {
			t.Errorf("%s = %q, want unset", key, got)
		}
	}
	if _, err := os.Stat(filepath.Join(stateHome, "forgectl", "mail")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the launch left a mail ledger: %v", err)
	}
	becomeWorker(t, env)
	if _, errOut, code := runSurface(t, "", "send", "coordinator", "hi"); code != exitUsage || !strings.Contains(errOut, "no coordinator to message") {
		t.Fatalf("send: exit %d, stderr %q", code, errOut)
	}
}

// TestWorkerMailRegisterFailureIsANote: an unwritable ledger never stops the
// launch.
func TestWorkerMailRegisterFailureIsANote(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := &workerMail{ledger: filepath.Join(file, "ledger"), name: "w1", coordinator: mail.Worker{Name: mail.CoordinatorName}}
	var warn bytes.Buffer
	m.register(launch.Invocation{Harness: "claude", CWD: "/w"}, &warn)
	if !strings.Contains(warn.String(), "cannot message its coordinator") {
		t.Fatalf("note = %q", warn.String())
	}
}

// TestWorkerNamesTheRosterReserves are refused before anything is created.
func TestWorkerNamesTheRosterReserves(t *testing.T) {
	for _, name := range []string{mail.CoordinatorName, mail.SystemSender} {
		_, err := prepareWorker(context.Background(), io.Discard, module.Deps{}, workerSpec{name: name, surface: workerSurfaceHc})
		if ExitCode(err) != exitUsage || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("--name %s: %v, want a reserved-name usage error", name, err)
		}
	}
}
